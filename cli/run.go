package cli

import (
	"errors"
	"net/url"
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

type execTask struct {
	title              string
	wrapper            string
	exe                string
	workDir            string
	args               []string
	clearArgs          bool
	env                []string
	protonOptions      []string
	protonRuntime      string
	steamProtonRuntime string
	prefix             string
	task               string
	steamRuntime       string
	noSteamRuntime     bool
	defaultLauncher    bool
	egsAuthPassword    bool
	verbose            bool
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

	et := &execTask{
		wrapper:         q.Get(vangogh_integration.UrlWrapperParameter),
		workDir:         q.Get(vangogh_integration.UrlWorkDirParameter),
		verbose:         q.Has(vangogh_integration.UrlVerboseParameter),
		task:            q.Get(vangogh_integration.UrlTaskParameter),
		defaultLauncher: q.Has(vangogh_integration.UrlDefaultLauncherParameter),
		egsAuthPassword: q.Has(vangogh_integration.UrlEgsAuthPassword),
		steamRuntime:    q.Get(vangogh_integration.UrlSteamRuntimeParameter),
		noSteamRuntime:  q.Has(vangogh_integration.UrlNoSteamRuntimeParameter),
	}

	if et.steamRuntime == "true" {
		et.steamRuntime = defaultSteamRuntime
	}

	if q.Has(vangogh_integration.UrlEnvParameter) {
		et.env = strings.Split(q.Get(vangogh_integration.UrlEnvParameter), ",")
	}

	if q.Has(vangogh_integration.UrlArgParameter) {
		for arg := range strings.SplitSeq(q.Get(vangogh_integration.UrlArgParameter), ",") {
			et.args = append(et.args, strings.TrimPrefix(arg, "\\"))
		}
	}

	protonRuntime := q.Get(vangogh_integration.UrlProtonRuntimeParameter)

	for runtime, runtimeName := range wine_integration.ProtonRuntimesNames {
		if runtimeName == protonRuntime {
			et.protonRuntime = runtime
			break
		}
	}

	et.steamProtonRuntime = q.Get(vangogh_integration.UrlSteamProtonRuntimeParameter)

	if q.Has(vangogh_integration.UrlProtonOptionParameter) {
		et.protonOptions = strings.Split(q.Get(vangogh_integration.UrlProtonOptionParameter), ",")
	}

	return Run(id, ii, et)
}

func Run(id string, request *InstallInfo, et *execTask) error {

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

	if et.steamRuntime != "" && et.noSteamRuntime {
		return errors.New("steam-runtime and no-steam-runtime cannot be used together")
	}

	if et.steamRuntime != "" && ii.Origin != data.SteamOrigin {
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

	if et, err = originGetExecTask(id, ii, originData, et, rdx); err != nil {
		return err
	}

	if err = osApplyLaunchOptions(id, ii, et, rdx); err != nil {
		return err
	}

	if err = osExec(id, ii, et, rdx); err != nil {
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

func originGetExecTask(id string, ii *InstallInfo, originData *data.OriginData, et *execTask, rdx redux.Writeable) (*execTask, error) {

	var err error

	switch ii.Origin {
	case data.VangoghOrigin:
		if et, err = vangoghGetExecTask(id, ii, rdx, et); err != nil {
			return nil, err
		}
	case data.SteamOrigin:
		if et, err = steamGetExecTask(id, ii, originData, rdx, et); err != nil {
			return nil, err
		}
	case data.EpicGamesOrigin:
		if et, err = egsGetExecTask(id, ii, originData, rdx, et); err != nil {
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

func osExecTaskGogGameInfo(absGogGameInfoPath string, operatingSystem vangogh_integration.OperatingSystem, et *execTask) (*execTask, error) {

	_, gogGameInfoFilename := filepath.Split(absGogGameInfoPath)

	eggia := nod.Begin(" running %s...", gogGameInfoFilename)
	defer eggia.Done()

	gogGameInfo, err := gog_integration.GetGogGameInfo(absGogGameInfoPath)
	if err != nil {
		return nil, err
	}

	switch operatingSystem {
	case vangogh_integration.MacOS:
		return macOsExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, et)
	case vangogh_integration.Linux:
		return linuxExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, et)
	case vangogh_integration.Windows:
		currentOs := vangogh_integration.CurrentOs()
		switch currentOs {
		case vangogh_integration.MacOS:
			return macOsExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, et)
		case vangogh_integration.Linux:
			return linuxExecTaskGogGameInfo(absGogGameInfoPath, gogGameInfo, et)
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

func osExec(id string, ii *InstallInfo, et *execTask, rdx redux.Readable) error {

	switch ii.OperatingSystem {
	case vangogh_integration.MacOS:
		return macOsExecTaskNative(id, ii, et)
	case vangogh_integration.Linux:
		switch et.steamRuntime {
		case "":
			return linuxExecTaskNative(et)
		default:
			return linuxSteamRuntimeNativeExecTask(id, ii, rdx, et)
		}
	case vangogh_integration.Windows:
		currentOs := vangogh_integration.CurrentOs()
		switch currentOs {
		case vangogh_integration.MacOS:
			return macOsWineExecTask(id, et)
		case vangogh_integration.Linux:
			switch et.steamRuntime {
			case "":
				return linuxProtonExecTask(id, et)
			default:
				return linuxSteamRuntimeExecTask(id, ii.OperatingSystem, rdx, et)
			}
		default:
			return currentOs.ErrUnsupported()
		}
	default:
		return ii.OperatingSystem.ErrUnsupported()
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
		et.env = append(et.env, env...)
	}

	return nil
}
