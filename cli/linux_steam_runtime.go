package cli

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/arelate/southern_light/steam_integration"
	"github.com/arelate/southern_light/steam_vdf"
	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/southern_light/wine_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/camino"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

// SteamRT runtimes this path supports (atm). Defaults to Steam Deck / SteamOS paths.
const defaultSteamRuntime = "4"

// steamRuntimeAppIds maps the CLI flag value to the runtime app id.
// Version 1 (scout) is not supported — it maps to version 2 (soldier).
var steamRuntimeAppIds = map[string]string{
	"1": "1391110",
	"2": "1391110",
	"3": "1628350",
	"4": "4183110",
}

// steamRuntimeDirNames maps the CLI flag value to the runtime directory name.
var steamRuntimeDirNames = map[string]string{
	"1": "SteamLinuxRuntime_soldier",
	"2": "SteamLinuxRuntime_soldier",
	"3": "SteamLinuxRuntime_sniper",
	"4": "SteamLinuxRuntime_4",
}

// steamRuntimeResolve maps the CLI flag value to the resolved runtime's app id and directory name.
func steamRuntimeResolve(version string) (appId, dirName string, err error) {
	appId, ok := steamRuntimeAppIds[version]
	if !ok {
		return "", "", fmt.Errorf("unknown steam runtime version %q (expected 1, 2, 3 or 4)", version)
	}
	return appId, steamRuntimeDirNames[version], nil
}

// steamRuntimeRuntimeDir returns the runtime directory at the Steam root and verifies it exists.
func steamRuntimeRuntimeDir(absSteamRoot, dirName string) (string, error) {
	// The runtime must be present in the Steam installation
	absRuntimeDir := filepath.Join(absSteamRoot, "steamapps", "common", dirName)
	if _, err := os.Stat(absRuntimeDir); err != nil {
		return "", fmt.Errorf("SteamRT runtime not found at %s: %w", absRuntimeDir, err)
	}
	return absRuntimeDir, nil
}

// steamRuntimeEntrypoint returns the runtime entry point at the given runtime
// directory and verifies it exists.
func steamRuntimeEntrypoint(absRuntimeDir string) (string, error) {
	// SteamRT entry point
	absRuntimeEntryPoint := filepath.Join(absRuntimeDir, "_v2-entry-point")
	if _, err := os.Stat(absRuntimeEntryPoint); err != nil {
		return "", fmt.Errorf("SteamRT is missing _v2-entry-point at %s: %w", absRuntimeEntryPoint, err)
	}
	return absRuntimeEntryPoint, nil
}

// SteamRT launch:
//
//	<RT>/_v2-entry-point --verb=waitforexitandrun -- <proton> waitforexitandrun <exe> [args...]
//
// the game process blocks until it exits.
func linuxSteamRuntimeExecTask(id string, operatingSystem vangogh_integration.OperatingSystem, rdx redux.Readable, et *execTask) error {

	srra := nod.Begin(" running %s with SteamRT, please wait...", et.title)
	defer srra.Done()

	if et.exe == "" {
		return errors.New("steam runtime launch requires a game exe")
	}

	// Steam root: ~/.local/share/Steam
	udhd, err := vangogh_integration.UserDataHomeDir()
	if err != nil {
		return err
	}
	absSteamRoot := filepath.Join(udhd, "Steam")

	// Resolve the requested runtime version
	appId, dirName, err := steamRuntimeResolve(et.steamRuntime)
	if err != nil {
		return err
	}

	// The runtime must be present in the Steam installation
	absRuntimeDir, err := steamRuntimeRuntimeDir(absSteamRoot, dirName)
	if err != nil {
		return err
	}

	absRuntimeEntryPoint, err := steamRuntimeEntrypoint(absRuntimeDir)
	if err != nil {
		return err
	}

	// Proton, same resolution as the normal Proton path
	protonRdx, err := redux.NewReader(vangogh_integration.AbsReduxDir(), data.WineBinariesVersionsProperty)
	if err != nil {
		return err
	}

	absProtonPath, err := linuxProtonRuntimePath(et, protonRdx)
	if err != nil {
		return err
	}

	absProtonPath, err = linuxProtonBinaryPath(absProtonPath)
	if err != nil {
		return err
	}

	// Proton must require the same runtime as the game (require_tool_appid)
	if err = linuxValidateProtonToolManifest(absProtonPath, appId); err != nil {
		return err
	}

	steamAccountName, steamID, err := steam_integration.GetSteamAccountNameId(absSteamRoot)
	if err != nil {
		fmt.Printf(" warning: could not read Steam account identity (%v), launching without it\n", err)
		steamAccountName, steamID = "", ""
	}

	if et.prefix != "" {
		if _, err = os.Stat(et.prefix); os.IsNotExist(err) {
			if err = os.MkdirAll(et.prefix, camino.DefaultFileMode); err != nil {
				return err
			}
		}
	}

	// Shader cache: Steam's per-game cache, same value Steam sets at launch
	// (<Steam>/steamapps/shadercache/<appid>)
	absShaderCacheDir := filepath.Join(absSteamRoot, "steamapps", "shadercache", id)
	for _, subdir := range []string{"nvidiav1", "DXVK_state_cache"} {
		if err = os.MkdirAll(filepath.Join(absShaderCacheDir, subdir), camino.DefaultFileMode); err != nil {
			return err
		}
	}

	// Wine log

	absWineLogPath := filepath.Join(
		camino.GetAbs(vangogh_integration.Logs),
		fmt.Sprintf("wine_%s.log", id))
	if err = os.MkdirAll(filepath.Dir(absWineLogPath), camino.DefaultFileMode); err != nil {
		return err
	}

	// The app's install dir
	absInstallDir, err := data.AbsSteamAppInstallDir(id, operatingSystem, rdx)
	if err != nil {
		return err
	}

	// Wrapper: the game exe is passed to the wrapper as its first argument
	gameExe := et.exe
	if et.wrapper != "" {
		et.exe = et.wrapper
		et.args = append([]string{gameExe}, et.args...)
	}

	// Compose the game environment into a map: identity and compat paths, the
	// driver shader cache (process values win), Wine, then the launch options
	// env and proton options (later wins).et.env is the existing execTask
	// transport for the launch options env.
	envAssignments := map[string]string{
		"SteamAppId":                       id,
		"SteamGameId":                      id,
		"STEAM_COMPAT_APP_ID":              id,
		"STEAM_COMPAT_CLIENT_INSTALL_PATH": absSteamRoot,
		"STEAM_COMPAT_INSTALL_PATH":        absInstallDir,
		"STEAM_COMPAT_TOOL_PATHS":          absProtonPath + ":" + absRuntimeDir,
		"STEAM_COMPAT_LIBRARY_PATHS":       filepath.Join(absSteamRoot, "steamapps"),
		"WINEDEBUG":                        "err+all,warn+module,warn+loaddll",
		"WINE_LOG_OUTPUT":                  absWineLogPath,
	}
	if steamID != "" {
		envAssignments["SteamUser"] = steamID
	}
	if steamAccountName != "" {
		envAssignments["SteamAppUser"] = steamAccountName
	}
	if et.prefix != "" {
		envAssignments["WINEPREFIX"] = et.prefix
		envAssignments["STEAM_COMPAT_DATA_PATH"] = et.prefix
	}
	// Driver shader cache, process values win
	shaderCacheEnv := map[string]string{
		"__GL_SHADER_DISK_CACHE":              "1",
		"__GL_SHADER_DISK_CACHE_PATH":         filepath.Join(absShaderCacheDir, "nvidiav1"),
		"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP": "1",
		"MESA_SHADER_CACHE_DIR":               absShaderCacheDir,
		"DXVK_STATE_CACHE_PATH":               filepath.Join(absShaderCacheDir, "DXVK_state_cache"),
	}
	for key, value := range shaderCacheEnv {
		if _, ok := os.LookupEnv(key); !ok {
			envAssignments[key] = value
		}
	}
	// Launch options env (wins over the defaults)
	for _, kv := range et.env {
		if key, value, ok := strings.Cut(kv, "="); ok {
			envAssignments[key] = value
		}
	}
	// Proton options (win over everything, like the normal Proton path)
	for _, option := range et.protonOptions {
		if optionEnv, ok := wine_integration.ProtonOptionsEnv[option]; ok {
			envAssignments[optionEnv] = "1"
		}
	}

	env := steamRuntimeEnv(envAssignments)

	if et.verbose {
		if et.wrapper != "" {
			pea := nod.Begin(" wrapper:")
			pea.EndWithResult(et.wrapper)
		}
		pea := nod.Begin(" exe:")
		pea.EndWithResult(gameExe)
		if len(et.args) > 0 {
			paa := nod.Begin(" arg:")
			paa.EndWithResult(strings.Join(et.args, " "))
		}
		if len(envAssignments) > 0 {
			pea = nod.Begin(" env:")
			pea.EndWithResult(strings.Join(encodeEnv(envAssignments), " "))
		}
	}

	// Replay Vulkan pipelines before launch, like Steam does.
	// Fail-safe: any problem is logged and the game launches anyway.
	steamRuntimePrecacheShaders(absShaderCacheDir, absSteamRoot, env, et.verbose)

	srtArgs := []string{
		"--verb=waitforexitandrun",
		"--",
		filepath.Join(absProtonPath, "proton"),
		"waitforexitandrun",
		et.exe}
	srtArgs = append(srtArgs, et.args...)

	cmd := exec.Command(absRuntimeEntryPoint, srtArgs...)

	if et.workDir != "" {
		cmd.Dir = et.workDir
	}

	cmd.Env = encodeEnv(env)

	// stdout goes to the terminal in verbose mode and is discarded otherwise.
	logFile, err := os.OpenFile(absWineLogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		cmd.Stderr = os.Stderr
	} else {
		defer logFile.Close()
		cmd.Stderr = logFile
	}

	if et.verbose {
		cmd.Stdout = os.Stdout
	}

	return cmd.Run()
}

// linuxSteamRuntimeNativeExecTask runs a native Linux game through the SteamRT container:
//
//	<RT>/_v2-entry-point --verb=waitforexitandrun -- <exe> [args...]
//
// the game process blocks until it exits.
func linuxSteamRuntimeNativeExecTask(id string, ii *InstallInfo, rdx redux.Readable, et *execTask) error {

	srra := nod.Begin(" running %s with SteamRT, please wait...", et.title)
	defer srra.Done()

	if et.exe == "" {
		return errors.New("steam runtime launch requires a game exe")
	}

	// Steam root: ~/.local/share/Steam
	udhd, err := vangogh_integration.UserDataHomeDir()
	if err != nil {
		return err
	}
	absSteamRoot := filepath.Join(udhd, "Steam")

	// Resolve the requested runtime version
	_, dirName, err := steamRuntimeResolve(et.steamRuntime)
	if err != nil {
		return err
	}

	// The runtime must be present in the Steam installation
	absRuntimeDir, err := steamRuntimeRuntimeDir(absSteamRoot, dirName)
	if err != nil {
		return err
	}

	absRuntimeEntryPoint, err := steamRuntimeEntrypoint(absRuntimeDir)
	if err != nil {
		return err
	}

	// The app's install dir, STEAM_COMPAT_INSTALL_PATH (best-effort)
	absInstallDir, err := originOsInstalledPath(id, ii, rdx)
	if err != nil {
		fmt.Printf(" warning: could not locate the install dir (%v), launching without it\n", err)
		absInstallDir = ""
	}

	// Wrapper: the game exe is passed to the wrapper as its first argument
	gameExe := et.exe
	if et.wrapper != "" {
		et.exe = et.wrapper
		et.args = append([]string{gameExe}, et.args...)
	}

	// Compose the game environment into a map: Steam compat paths,
	// then the launch options env (later wins). et.env is the existing
	// execTask transport for the launch options env.
	envAssignments := map[string]string{
		"SteamAppId":                       id,
		"STEAM_COMPAT_APP_ID":              id,
		"STEAM_COMPAT_CLIENT_INSTALL_PATH": absSteamRoot,
		"STEAM_COMPAT_TOOL_PATHS":          absRuntimeDir,
		"STEAM_COMPAT_LIBRARY_PATHS":       filepath.Join(absSteamRoot, "steamapps"),
	}
	if absInstallDir != "" {
		envAssignments["STEAM_COMPAT_INSTALL_PATH"] = absInstallDir
	}
	// Launch options env (wins over the defaults)
	for _, kv := range et.env {
		if key, value, ok := strings.Cut(kv, "="); ok {
			envAssignments[key] = value
		}
	}

	env := steamRuntimeEnv(envAssignments)

	if et.verbose {
		if et.wrapper != "" {
			pea := nod.Begin(" wrapper:")
			pea.EndWithResult(et.wrapper)
		}
		pea := nod.Begin(" exe:")
		pea.EndWithResult(gameExe)
		if len(et.args) > 0 {
			paa := nod.Begin(" arg:")
			paa.EndWithResult(strings.Join(et.args, " "))
		}
		if len(envAssignments) > 0 {
			pea = nod.Begin(" env:")
			pea.EndWithResult(strings.Join(encodeEnv(envAssignments), " "))
		}
	}

	args := []string{"--verb=waitforexitandrun", "--", et.exe}
	args = append(args, et.args...)

	cmd := exec.Command(absRuntimeEntryPoint, args...)

	if et.workDir != "" {
		cmd.Dir = et.workDir
	}

	cmd.Env = encodeEnv(env)

	if et.verbose {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
	}

	return cmd.Run()
}

func linuxProtonBinaryPath(absProtonPath string) (string, error) {

	if _, err := os.Stat(filepath.Join(absProtonPath, "proton")); err != nil {
		return "", fmt.Errorf("proton binary not found at %s: %w", filepath.Join(absProtonPath, "proton"), err)
	}

	return absProtonPath, nil
}

func linuxValidateProtonToolManifest(absProtonPath, expectedAppId string) error {

	var absToolManifestPath string
	for _, fn := range []string{"toolmanifest.vdf", "toolmanifest_x86_64.vdf"} {
		candidate := filepath.Join(absProtonPath, fn)
		if _, err := os.Stat(candidate); err == nil {
			absToolManifestPath = candidate
			break
		}
	}

	if absToolManifestPath == "" {
		return errors.New("no toolmanifest.vdf found in proton directory " + absProtonPath)
	}

	toolManifestFile, err := os.Open(absToolManifestPath)
	if err != nil {
		return err
	}
	defer toolManifestFile.Close()

	kvToolManifest, err := steam_vdf.ReadText(toolManifestFile)
	if err != nil {
		return err
	}

	requireToolAppId, ok := kvToolManifest.Val("manifest", "require_tool_appid")
	if !ok {
		return errors.New("require_tool_appid not found in " + absToolManifestPath)
	}

	if requireToolAppId != expectedAppId {
		return fmt.Errorf("unknown require_tool_appid %s in %s (expected %s)",
			requireToolAppId,
			absToolManifestPath,
			expectedAppId)
	}

	return nil
}

// steamRuntimeEnv composes the game environment: the process environment,
// overridden by the given assignments.
func steamRuntimeEnv(assignments map[string]string) map[string]string {

	env := make(map[string]string)

	// base environment
	for _, kv := range os.Environ() {
		if key, value, ok := strings.Cut(kv, "="); ok {
			env[key] = value
		}
	}

	for key, value := range assignments {
		env[key] = value
	}

	// steam_api / steamclient / lsteamclient must not be overridden
	filterSteamOverrides(env)

	return env
}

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

// steamRuntimePrecacheShaders replays the game's Vulkan pipeline databases
// with Steam's fossilize_replay before launch.
// Fail-safe: any problem is logged and the game launches anyway.
func steamRuntimePrecacheShaders(absShaderCacheDir, absSteamRoot string, env map[string]string, verbose bool) {

	databases := steamRuntimeShaderDatabases(absShaderCacheDir)
	if len(databases) == 0 {
		return
	}

	replayer := steamRuntimeFindReplayer(absSteamRoot)
	if replayer == "" {
		return
	}

	fingerprint := steamRuntimeShaderFingerprint(databases)
	if steamRuntimeShaderUpToDate(absShaderCacheDir, fingerprint) {
		return
	}

	threads := runtime.NumCPU()
	if threads < 1 {
		threads = 1
	}

	args := []string{"--progress", "--num-threads", strconv.Itoa(threads)}
	args = append(args, databases...)

	cmd := exec.Command(replayer, args...)
	cmd.Env = encodeEnv(env)
	if verbose {
		cmd.Stderr = os.Stderr
	}

	if err := cmd.Run(); err != nil {
		fmt.Printf(" warning: shader pre-caching failed (%v), launching anyway\n", err)
		return
	}

	if err := steamRuntimeWriteShaderMarker(absShaderCacheDir, fingerprint); err != nil {
		fmt.Printf(" warning: could not record shader replay (%v)\n", err)
	}
}

// steamRuntimeShaderDatabases returns the pipeline databases worth replaying.
func steamRuntimeShaderDatabases(absShaderCacheDir string) []string {

	foz := filepath.Join(absShaderCacheDir, "fozpipelinesv6")

	var found []string
	for _, name := range []string{"steam_pipeline_cache.foz", "steamapp_pipeline_cache.foz"} {
		p := filepath.Join(foz, name)
		if isFile(p) {
			found = append(found, p)
		}
	}

	// Per-run recordings: steamapprun_pipeline_cache.*/
	entries, err := os.ReadDir(foz)
	if err == nil {
		var runs []string
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "steamapprun_pipeline_cache") {
				continue
			}
			p := filepath.Join(foz, e.Name(), "steam_pipeline_cache.foz")
			if isFile(p) {
				runs = append(runs, p)
			}
		}
		sort.Strings(runs)
		found = append(found, runs...)
	}

	return found
}

// steamRuntimeFindReplayer locates fossilize_replay.
func steamRuntimeFindReplayer(absSteamRoot string) string {

	for _, envVar := range []string{"THEO_FOSSILIZE_REPLAY"} {
		if p := os.Getenv(envVar); p != "" {
			return p
		}
	}

	p := filepath.Join(absSteamRoot, "ubuntu12_64", "fossilize_replay")
	if isFile(p) {
		return p
	}

	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		for _, name := range []string{"fossilize_replay", "fossilize-replay"} {
			p := filepath.Join(dir, name)
			if isFile(p) {
				return p
			}
		}
	}

	return ""
}

// steamRuntimeShaderFingerprint identifies a replay's inputs.
func steamRuntimeShaderFingerprint(databases []string) string {

	var parts []string
	for _, db := range databases {
		if stamp := fileStamp(db); stamp != "" {
			parts = append(parts, fmt.Sprintf("%s=%s", db, stamp))
		}
	}
	parts = append(parts, steamRuntimeDriverKey())
	return strings.Join(parts, "\n")
}

// steamRuntimeDriverKey changes when the Vulkan driver does.
func steamRuntimeDriverKey() string {

	var parts []string

	if data, err := os.ReadFile("/proc/driver/nvidia/version"); err == nil {
		if line := strings.Split(string(data), "\n")[0]; line != "" {
			parts = append(parts, strings.TrimSpace(line))
		}
	}

	for _, dir := range []string{"/usr/share/vulkan/icd.d", "/etc/vulkan/icd.d"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if stamp := fileStamp(p); stamp != "" {
				parts = append(parts, fmt.Sprintf("%s=%s", p, stamp))
			}
		}
	}

	return strings.Join(parts, "|")
}

func fileStamp(path string) string {

	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().Unix())
}

func steamRuntimeShaderUpToDate(absShaderCacheDir, fingerprint string) bool {

	f, err := os.Open(filepath.Join(absShaderCacheDir, "fozpipelinesv6", "theo_replay.json"))
	if err != nil {
		return false
	}
	defer f.Close()

	var marker struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.UnmarshalRead(f, &marker); err != nil {
		return false
	}

	return marker.Fingerprint == fingerprint
}

func steamRuntimeWriteShaderMarker(absShaderCacheDir, fingerprint string) error {

	foz := filepath.Join(absShaderCacheDir, "fozpipelinesv6")
	if err := os.MkdirAll(foz, camino.DefaultFileMode); err != nil {
		return err
	}

	f, err := os.OpenFile(filepath.Join(foz, "theo_replay.json"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	return json.MarshalWrite(f, map[string]string{"fingerprint": fingerprint})
}

func isFile(path string) bool {

	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
