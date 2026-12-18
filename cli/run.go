package cli

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/arelate/southern_light/gog_integration"
	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/southern_light/wine_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

// runOptions is the CLI-parse-level request for a launch. It is consumed during
// preparation only; the exec point never reads it.
type runOptions struct {
	task               string
	defaultLauncher    bool
	noSteamRuntime     bool
	steamRuntime       string   // raw CLI version "1".."4" or ""
	protonRuntime      string   // CLI proton runtime id
	steamProtonRuntime string   // CLI steam proton runtime name
	protonOptions      []string // deprecated — translated to env at prep; use --env
	egsAuthPassword    bool
	verbose            bool
	workDir            string
	wrapper            string
	env                map[string]string
	args               []string
}

// steamRuntime is the resolved SteamRT runtime.
type steamRuntime struct {
	version       string // "1".."4"
	appId         string // runtime app id (manifest validation)
	absEntryPoint string // resolved + verified
}

// execTask is the prepared, pure-execution description of a launch.
type execTask struct {
	title           string
	exe             string
	args            []string
	workDir         string
	wrapper         string
	prefix          string
	env             map[string]string
	steamRt         *steamRuntime
	protonPath      string
	umuConfigPath   string
	wineLogPath     string
	verbose         bool
	egsAuthPassword bool // prep-only (exchange-code arg); never read by exec
}

// copyCliFields copies the CLI-level fields onto a freshly prepared execTask.
// exe and workDir are handled per-origin; the launch config's values are
// overwritten only where the CLI explicitly wins.
func copyCliFields(et *execTask, run *runOptions) {
	if len(run.args) > 0 {
		et.args = make([]string, len(run.args))
		copy(et.args, run.args)
	}
	et.env = make(map[string]string, len(run.env))
	maps.Copy(et.env, run.env)
	et.wrapper = run.wrapper
	et.verbose = run.verbose
	et.egsAuthPassword = run.egsAuthPassword
}

func RunHandler(u *url.URL) error {

	q := u.Query()

	id := q.Get(vangogh_integration.UrlIdParameter)

	operatingSystem := vangogh_integration.AnyOperatingSystem
	if q.Has(vangogh_integration.UrlOperatingSystemParameter) {
		operatingSystem = vangogh_integration.ParseOperatingSystem(q.Get(vangogh_integration.UrlOperatingSystemParameter))
	}

	var langCode string
	if q.Has(vangogh_integration.UrlLanguageCodeParameter) {
		langCode = q.Get(vangogh_integration.UrlLanguageCodeParameter)
	}

	ii := &InstallInfo{
		OperatingSystem: operatingSystem,
		LangCode:        langCode,
		force:           q.Has(vangogh_integration.UrlForceParameter),
	}

	run := &runOptions{
		wrapper:         q.Get(vangogh_integration.UrlWrapperParameter),
		workDir:         q.Get(vangogh_integration.UrlWorkDirParameter),
		verbose:         q.Has(vangogh_integration.UrlVerboseParameter),
		task:            q.Get(vangogh_integration.UrlTaskParameter),
		defaultLauncher: q.Has(vangogh_integration.UrlDefaultLauncherParameter),
		egsAuthPassword: q.Has(vangogh_integration.UrlEgsAuthPassword),
		steamRuntime:    q.Get(vangogh_integration.UrlSteamRuntimeParameter),
		noSteamRuntime:  q.Has(vangogh_integration.UrlNoSteamRuntimeParameter),
	}

	if run.steamRuntime == "true" {
		run.steamRuntime = defaultSteamRuntime
	}

	if q.Has(vangogh_integration.UrlEnvParameter) {
		run.env = decodeEnv(strings.Split(q.Get(vangogh_integration.UrlEnvParameter), ","))
	}

	if q.Has(vangogh_integration.UrlArgParameter) {
		for arg := range strings.SplitSeq(q.Get(vangogh_integration.UrlArgParameter), ",") {
			run.args = append(run.args, strings.TrimPrefix(arg, "\\"))
		}
	}

	protonRuntime := q.Get(vangogh_integration.UrlProtonRuntimeParameter)

	for runtime, runtimeName := range wine_integration.ProtonRuntimesNames {
		if runtimeName == protonRuntime {
			run.protonRuntime = runtime
			break
		}
	}

	run.steamProtonRuntime = q.Get(vangogh_integration.UrlSteamProtonRuntimeParameter)

	if q.Has(vangogh_integration.UrlProtonOptionParameter) {
		run.protonOptions = strings.Split(q.Get(vangogh_integration.UrlProtonOptionParameter), ",")
		fmt.Printf(" warning: --proton-option is deprecated, use --env instead\n")
	}

	return Run(id, ii, run)
}

func Run(id string, request *InstallInfo, run *runOptions) error {

	playSessionStart := time.Now()

	ra := nod.NewProgress("running product %s...", id)
	defer ra.Done()

	rdx, err := redux.NewWriter(vangogh_integration.AbsReduxDir(), data.AllProperties()...)
	if err != nil {
		return err
	}

	ii, err := matchInstalledInfo(id, request, rdx)

	if errors.Is(err, ErrInstallInfoNotFound) {

		// try to reverse-find id assuming we got the title fragment as id
		id, err = installedIdFromNameFragment(id, rdx)
		if err != nil {
			return err
		}

		ii, err = matchInstalledInfo(id, request, rdx)
		if err != nil {
			return err
		}

	} else if err != nil {
		return err
	}

	if run.steamRuntime != "" && run.noSteamRuntime {
		return errors.New("steam-runtime and no-steam-runtime cannot be used together")
	}

	if run.steamRuntime != "" && ii.Origin != data.SteamOrigin {
		return errors.New("steam-runtime is only supported for Steam origin games")
	}

	vangogh_integration.PrintParams([]string{id},
		[]vangogh_integration.OperatingSystem{ii.OperatingSystem},
		[]string{ii.LangCode},
		ii.NoDlcs,
		false,
		false)

	if err = setLastRunDate(rdx, id); err != nil {
		return err
	}

	originData, err := originGetData(id, ii, rdx, false)
	if err != nil {
		return err
	}

	et, err := originGetExecTask(id, ii, originData, run, rdx)
	if err != nil {
		return err
	}

	if err = osApplyLaunchOptions(id, ii, et, rdx); err != nil {
		return err
	}

	if err = osPrepareExecTask(id, ii, et, originData, run, rdx); err != nil {
		return err
	}

	if err = osExec(ii, et, rdx); err != nil {
		return err
	}

	playSessionDuration := time.Since(playSessionStart)

	if err = recordPlaytime(rdx, id, playSessionDuration); err != nil {
		return err
	}

	return updateTotalPlaytime(rdx, id)
}

func installedIdFromNameFragment(name string, rdx redux.Readable) (string, error) {

	if err := rdx.MustHave(data.InstallInfoProperty); err != nil {
		return "", err
	}

	name = strings.ToLower(name)
	var ids []string
	var titles []string

	for id := range rdx.Keys(data.InstallInfoProperty) {

		title, err := data.GetTitleProperty(id, rdx)
		if err != nil {
			return "", err
		}

		if strings.Contains(strings.ToLower(title), name) {
			ids = append(ids, id)
			titles = append(titles, title)
		}
	}

	switch len(ids) {
	case 0:
		return "", errors.New("no installed product title matches name: " + name)
	case 1:
		return ids[0], nil
	default:
		return "", errors.New(strconv.Itoa(len(ids)) + " installed product titles match " + name + ": " + strings.Join(titles, "; "))
	}
}

func setLastRunDate(rdx redux.Writeable, id string) error {

	if err := rdx.MustHave(data.LastRunDateProperty); err != nil {
		return err
	}

	fmtUtcNow := time.Now().UTC().Format(time.RFC3339)
	return rdx.ReplaceValues(data.LastRunDateProperty, id, fmtUtcNow)
}

func recordPlaytime(rdx redux.Writeable, id string, dur time.Duration) error {

	if err := rdx.MustHave(data.PlaytimeMinutesProperty); err != nil {
		return err
	}

	// this will lose some seconds precision
	fmtDur := strconv.FormatInt(int64(dur.Minutes()), 10)

	return rdx.AddValues(data.PlaytimeMinutesProperty, id, fmtDur)
}

func updateTotalPlaytime(rdx redux.Writeable, id string) error {
	if err := rdx.MustHave(data.PlaytimeMinutesProperty, data.TotalPlaytimeMinutesProperty); err != nil {
		return err
	}

	var totalPlaytimeMinutes int64
	if tpms, ok := rdx.GetAllValues(data.PlaytimeMinutesProperty, id); ok && len(tpms) > 0 {
		for _, mins := range tpms {
			if mini, err := strconv.ParseInt(mins, 10, 64); err == nil {
				totalPlaytimeMinutes += mini
			} else {
				return err
			}
		}
	}

	if totalPlaytimeMinutes > 0 {
		return rdx.ReplaceValues(data.TotalPlaytimeMinutesProperty, id, strconv.FormatInt(totalPlaytimeMinutes, 10))
	} else {
		return nil
	}
}

func originGetExecTask(id string, ii *InstallInfo, originData *data.OriginData, run *runOptions, rdx redux.Writeable) (*execTask, error) {

	var err error
	var et *execTask

	switch ii.Origin {
	case data.VangoghOrigin:
		if et, err = vangoghGetExecTask(id, ii, run, rdx); err != nil {
			return nil, err
		}
	case data.SteamOrigin:
		if et, err = steamGetExecTask(id, ii, originData, run, rdx); err != nil {
			return nil, err
		}
	case data.EpicGamesOrigin:
		if et, err = egsGetExecTask(id, ii, originData, run, rdx); err != nil {
			return nil, err
		}
	default:
		return nil, ii.Origin.ErrUnsupportedOrigin()
	}

	return et, nil
}

func osConfirmRunnability(operatingSystem vangogh_integration.OperatingSystem) error {
	if operatingSystem == vangogh_integration.MacOS && vangogh_integration.CurrentOs() != vangogh_integration.MacOS {
		return errors.New("running macOS versions is only supported on macOS")
	}
	if operatingSystem == vangogh_integration.Linux && vangogh_integration.CurrentOs() != vangogh_integration.Linux {
		return errors.New("running Linux versions is only supported on Linux")
	}
	return nil
}

func osFindGogGameInfo(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {

	var gogGameInfoPath string
	var err error

	switch ii.OperatingSystem {
	case vangogh_integration.MacOS:
		gogGameInfoPath, err = macOsFindGogGameInfo(id, ii, rdx)
	case vangogh_integration.Linux:
		gogGameInfoPath, err = linuxFindGogGameInfo(id, ii, rdx)
	case vangogh_integration.Windows:
		currentOs := vangogh_integration.CurrentOs()
		switch currentOs {
		case vangogh_integration.MacOS:
			fallthrough
		case vangogh_integration.Linux:
			gogGameInfoPath, err = prefixFindGogGameInfo(id, ii, rdx)
		default:
			return "", currentOs.ErrUnsupported()
		}
	default:
		return "", ii.OperatingSystem.ErrUnsupported()
	}

	if err != nil {
		return "", err
	}

	return gogGameInfoPath, nil
}

func osExecTaskGogGameInfo(absGogGameInfoPath string, operatingSystem vangogh_integration.OperatingSystem, task string, et *execTask) (*execTask, error) {

	_, gogGameInfoFilename := filepath.Split(absGogGameInfoPath)

	eggia := nod.Begin(" running %s...", gogGameInfoFilename)
	defer eggia.Done()

	gogGameInfo, err := gog_integration.GetGogGameInfo(absGogGameInfoPath)
	if err != nil {
		return nil, err
	}

	switch operatingSystem {
	case vangogh_integration.MacOS:
		return macOsExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, task, et)
	case vangogh_integration.Linux:
		return linuxExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, task, et)
	case vangogh_integration.Windows:
		currentOs := vangogh_integration.CurrentOs()
		switch currentOs {
		case vangogh_integration.MacOS:
			return macOsExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, task, et)
		case vangogh_integration.Linux:
			return linuxExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, task, et)
		default:
			return nil, currentOs.ErrUnsupported()
		}
	default:
		return nil, operatingSystem.ErrUnsupported()
	}
}

func osFindDefaultLauncher(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {

	var defaultLauncherPath string
	var err error

	switch ii.OperatingSystem {
	case vangogh_integration.MacOS:
		defaultLauncherPath, err = macOsFindBundleApp(id, ii, rdx)
	case vangogh_integration.Linux:
		defaultLauncherPath, err = linuxFindStartSh(id, ii, rdx)
	case vangogh_integration.Windows:
		currentOs := vangogh_integration.CurrentOs()
		switch currentOs {
		case vangogh_integration.MacOS:
			fallthrough
		case vangogh_integration.Linux:
			defaultLauncherPath, err = prefixFindGogGamesLnk(id, ii, rdx)
		default:
			return "", currentOs.ErrUnsupported()
		}
	default:
		return "", ii.OperatingSystem.ErrUnsupported()
	}

	if err != nil {
		return "", err
	}

	return defaultLauncherPath, nil
}

func osExecTaskDefaultLauncher(absDefaultLauncherPath string, operatingSystem vangogh_integration.OperatingSystem, et *execTask) (*execTask, error) {

	_, defaultLauncherFilename := filepath.Split(absDefaultLauncherPath)

	et.title = defaultLauncherFilename

	eggia := nod.Begin(" running %s...", defaultLauncherFilename)
	defer eggia.Done()

	switch operatingSystem {
	case vangogh_integration.MacOS:
		return macOsExecTaskBundleApp(absDefaultLauncherPath, et)
	case vangogh_integration.Linux:
		return linuxExecTaskStartSh(absDefaultLauncherPath, et)
	case vangogh_integration.Windows:
		currentOs := vangogh_integration.CurrentOs()
		switch currentOs {
		case vangogh_integration.MacOS:
			fallthrough
		case vangogh_integration.Linux:
			et.exe = absDefaultLauncherPath
		default:
			return nil, currentOs.ErrUnsupported()
		}
	default:
		return nil, operatingSystem.ErrUnsupported()
	}

	return et, nil
}

func osExec(ii *InstallInfo, et *execTask, rdx redux.Readable) error {

	switch vangogh_integration.CurrentOs() {
	case vangogh_integration.MacOS:
		return macOsExecTask(ii, et, rdx)
	case vangogh_integration.Linux:
		return linuxExecTask(ii, et, rdx)
	default:
		return vangogh_integration.CurrentOs().ErrUnsupported()
	}
}

func windowsToNixPath(wp string) string {
	return strings.Replace(wp, "\\", "/", -1)
}

func osApplyLaunchOptions(id string, ii *InstallInfo, et *execTask, rdx redux.Readable) error {

	if err := rdx.MustHave(
		data.LaunchOptionsExeProperty,
		data.LaunchOptionsArgProperty,
		data.LaunchOptionsEnvProperty); err != nil {
		return err
	}

	appOsLangCode := data.AppOsLangCode(id, ii.OperatingSystem, ii.LangCode)

	if wrapper, ok := rdx.GetLastVal(data.LaunchOptionsWrapperProperty, appOsLangCode); ok && wrapper != "" {
		et.wrapper = wrapper
	}

	if exe, ok := rdx.GetLastVal(data.LaunchOptionsExeProperty, appOsLangCode); ok && exe != "" {
		et.exe = exe
	}

	if args, ok := rdx.GetAllValues(data.LaunchOptionsArgProperty, appOsLangCode); ok {
		et.args = append(et.args, args...)
	}

	requiresEap := et.egsAuthPassword
	if eap, ok := rdx.GetLastVal(data.LaunchOptionsEgsAuthPasswordProperty, appOsLangCode); ok && eap == vangogh_integration.TrueValue {
		requiresEap = true
	}

	if requiresEap {
		if egsAuthPassword, err := egsAuthPassword(); err == nil {
			et.args = append(et.args, egsAuthPasswordArgPfx+egsAuthPassword)
		} else {
			return err
		}
	}

	if env, ok := rdx.GetAllValues(data.LaunchOptionsEnvProperty, appOsLangCode); ok {
		maps.Copy(et.env, decodeEnv(env))
	}

	return nil
}

// osPrepareExecTask resolves the runtime and composes the final environment.
// It is called only in the run flow — never in the preset flow, where et.env
// must stay the raw CLI env for LaunchOptions to write.
func osPrepareExecTask(id string, ii *InstallInfo, et *execTask, originData *data.OriginData, run *runOptions, rdx redux.Readable) error {

	// SteamRT applies on Linux only. An explicit -steam-runtime flag wins;
	// native Linux Steam games auto-resolve their runtime from the appinfo's
	// app_mappings — Steam maps these games to SteamRT even when the compatibility
	// section says "native". -no-steam-runtime disables SteamRT entirely.
	version := run.steamRuntime
	if run.noSteamRuntime {
		version = ""
	} else if vangogh_integration.CurrentOs() == vangogh_integration.Linux &&
		ii.Origin == data.SteamOrigin && ii.OperatingSystem == vangogh_integration.Linux &&
		version == "" && originData != nil && originData.AppInfoKv != nil {
		version = steamAppInfoLinuxRuntime(id, originData.AppInfoKv)
	}

	if version != "" && vangogh_integration.CurrentOs() == vangogh_integration.Linux {
		return osPrepareSteamRt(id, ii, et, run, version, rdx)
	}

	if ii.OperatingSystem == vangogh_integration.Windows && vangogh_integration.CurrentOs() == vangogh_integration.Linux {
		return osPrepareProton(id, et, run, rdx)
	}

	return osPrepareNative(id, ii, et)
}

// osPrepareNative composes the environment for a native launch: the process
// environment, Steam identity for Steam games, then the launch options env.
func osPrepareNative(id string, ii *InstallInfo, et *execTask) error {

	envAssignments := map[string]string{}
	if ii.Origin == data.SteamOrigin {
		envAssignments["SteamAppId"] = id
	}

	et.env = composeEnv(envAssignments, et.env, nil)

	return nil
}

// composeEnv composes the final game environment: the process environment,
// overridden by the given base assignments, the launch options env (later wins)
// and the deprecated proton options (last).
func composeEnv(base, launchOptions map[string]string, protonOptions []string) map[string]string {

	assignments := make(map[string]string, len(base)+len(launchOptions)+len(protonOptions))
	maps.Copy(assignments, base)
	maps.Copy(assignments, launchOptions)
	for _, option := range protonOptions {
		if optionEnv, ok := wine_integration.ProtonOptionsEnv[option]; ok {
			assignments[optionEnv] = "1"
		}
	}

	env := make(map[string]string)
	for _, kv := range os.Environ() {
		if key, value, ok := strings.Cut(kv, "="); ok {
			env[key] = value
		}
	}
	maps.Copy(env, assignments)
	filterSteamOverrides(env)

	return env
}

// filterSteamOverrides removes steam_api / steamclient / lsteamclient overrides
// from WINEDLLOVERRIDES — Steam must own those DLLs.
func filterSteamOverrides(env map[string]string) {

	raw, ok := env["WINEDLLOVERRIDES"]
	if !ok {
		return
	}

	kept := make([]string, 0, 4)
	for _, entry := range strings.Split(raw, ",") {
		dll, _, _ := strings.Cut(entry, "=")
		dll = strings.ToLower(strings.TrimSpace(dll))
		if dll == "steam_api" || dll == "steamclient" || dll == "lsteamclient" {
			continue
		}
		kept = append(kept, entry)
	}

	if len(kept) == 0 {
		delete(env, "WINEDLLOVERRIDES")
	} else {
		env["WINEDLLOVERRIDES"] = strings.Join(kept, ",")
	}
}

// progressFlavor returns the progress line format for the launch.
func progressFlavor(ii *InstallInfo, et *execTask) string {

	switch {
	case et.steamRt != nil:
		return " running %s with SteamRT, please wait..."
	case ii.OperatingSystem == vangogh_integration.Windows && vangogh_integration.CurrentOs() == vangogh_integration.MacOS:
		return " running %s with WINE, please wait..."
	case ii.OperatingSystem == vangogh_integration.Windows && vangogh_integration.CurrentOs() == vangogh_integration.Linux:
		return " running %s with Proton, please wait..."
	default:
		return " running %s..."
	}
}

// debugPrint prints the launch configuration in verbose mode.
func debugPrint(et *execTask) {

	if !et.verbose {
		return
	}

	if et.wrapper != "" {
		pwa := nod.Begin(" wrapper:")
		pwa.EndWithResult(et.wrapper)
	}

	pea := nod.Begin(" exe:")
	pea.EndWithResult(et.exe)

	if len(et.args) > 0 {
		paa := nod.Begin(" arg:")
		paa.EndWithResult(strings.Join(et.args, " "))
	}

	if len(et.env) > 0 {
		pea := nod.Begin(" env:")
		pea.EndWithResult(strings.Join(encodeEnv(et.env), " "))
	}
}

// wrapperArgs resolves the wrapper program and its argument list: the game exe
// is passed to the wrapper as its first argument.
func wrapperArgs(et *execTask) (program string, args []string) {

	if et.wrapper == "" {
		return et.exe, et.args
	}

	args = make([]string, 0, len(et.args)+1)
	args = append(args, et.exe)
	args = append(args, et.args...)
	return et.wrapper, args
}
