package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/arelate/southern_light/gog_integration"
	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/boggydigital/camino"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

const (
	catCmdPfx    = "cat "
	appBundleExt = ".app"
	pkgExt       = ".pkg"
)

const (
	relPayloadPath         = "package.pkg/Scripts/payload"
	relMacOsGogGameInfoDir = "Contents/Resources"
)

const (
	installerTypeGame = "game"
	installerTypeDlc  = "dlc"
)

var (
	ErrMissingExtractedPayload       = errors.New("cannot locate extracted payload")
	ErrUnknownPostInstallCommand     = errors.New("unknown postinstall command")
	ErrCatCommandSourceIsEmpty       = errors.New("cat command source glob is empty")
	ErrCatCommandDstPathIsEmpty      = errors.New("cat command destination path is empty")
	ErrNoFilesMatchSourceGlobPattern = errors.New("no files match source glob pattern")
	ErrNoMacOsAppBundle              = errors.New("cannot locate macOS app bundle")
)

func macOsUnpackInstallers(id string, downloadsList vangogh_integration.DownloadsList, gogFilenames map[string]string, unpackDir string, force bool) error {

	mui := nod.Begin(" unpacking %s installers with pkgutil, please wait...", id)
	defer mui.Done()

	downloadsDir := camino.GetAbs(vangogh_integration.Downloads)
	productDownloadsDir := filepath.Join(downloadsDir, id)

	installerUnpacked := false

	for _, dl := range downloadsList {

		var localFilename string
		if localFilename = gogFilenames[dl.ManualUrl]; localFilename == "" {
			continue
		}

		if !isExecutable(localFilename, vangogh_integration.MacOS) {
			continue
		}

		// only unpack first Installer pkg, as that should achieve intended outcome
		// certain games (e.g. Baldur's Gate 3) ship additional language patches
		// that are likely not desired for default unpacking
		if dl.DownloadType == vangogh_integration.Installer && installerUnpacked && !force {
			continue
		}

		absInstallerPath := filepath.Join(productDownloadsDir, localFilename)

		if err := macOsUnpackLink(localFilename, absInstallerPath, unpackDir); err != nil {
			return err
		}

		if dl.DownloadType == vangogh_integration.Installer {
			installerUnpacked = true
		}
	}

	return nil
}

func macOsUnpackWindowsInstallers(id string, ii *InstallInfo, localFilenames []string, rdx redux.Readable, unpackDir string) error {

	var innoextractInstalled bool
	switch ii.NoInnoextract {
	case false:
		innoextractInstalled = macOsIsInnoextractInstalled()
	default:
		// do nothing
	}

	switch innoextractInstalled {
	case true:
		return macOsInnoextractInstallers(id, ii, localFilenames, unpackDir)
	default:
		return prefixRunInstallers(id, ii, localFilenames, rdx, unpackDir)
	}
}

func macOsIsInnoextractInstalled() bool {
	_, err := exec.LookPath(innoextractBinaryFn)

	switch err {
	case nil:
		return true
	default:
		return false
	}
}

func macOsInnoextractInstallers(id string, ii *InstallInfo, localFilenames []string, unpackDir string) error {

	miia := nod.Begin(" innoextract %s installers for %s-%s...", id, vangogh_integration.Windows, ii.LangCode)
	defer miia.Done()

	downloadsDir := camino.GetAbs(vangogh_integration.Downloads)

	innoextractPath, err := exec.LookPath(innoextractBinaryFn)
	if err != nil {
		return err
	}

	for _, localFilename := range localFilenames {

		if !isExecutable(localFilename, vangogh_integration.Windows) {
			continue
		}

		absDstDir := filepath.Join(unpackDir, localFilename)
		if _, err = os.Stat(absDstDir); os.IsNotExist(err) {
			if err = os.MkdirAll(absDstDir, camino.DefaultFileMode); err != nil {
				return err
			}
		}

		absInstallerPath := filepath.Join(downloadsDir, id, localFilename)
		absUnpackDir := filepath.Join(unpackDir, localFilename)

		if err = nixInnoextract(innoextractPath, absInstallerPath, absUnpackDir); err != nil {
			return err
		}
	}

	return nil
}

func macOsUnpackLink(localFilename string, linkPath, unpackDir string) error {

	mpuea := nod.Begin(" unpacking %s with pkgutil, please wait...", localFilename)
	defer mpuea.Done()

	unpackLinkDir := filepath.Join(unpackDir, localFilename)

	unpackLinkParentDir, _ := filepath.Split(unpackLinkDir)

	if _, err := os.Stat(unpackLinkParentDir); os.IsNotExist(err) {
		if err = os.MkdirAll(unpackLinkParentDir, camino.DefaultFileMode); err != nil {
			return err
		}
	}

	cmd := exec.Command("pkgutil", "--verbose", "--expand-full", linkPath, unpackLinkDir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

func macOsReduceBundleNameProperty(id string, localFilenames []string, unpackDir string, rdx redux.Writeable) error {

	mrbna := nod.Begin(" reducing %s bundle names...", id)
	defer mrbna.Done()

	if err := rdx.MustHave(vangogh_integration.GogBundleNameProperty); err != nil {
		return err
	}

	for _, localFilename := range localFilenames {

		if !isExecutable(localFilename, vangogh_integration.MacOS) {
			continue
		}

		absPostInstallScriptPath := PostInstallScriptPath(unpackDir, localFilename)
		postInstallScript, err := ParsePostInstallScript(absPostInstallScriptPath)
		if err != nil {
			return err
		}

		if postInstallScript.installerType != installerTypeGame {
			continue
		}

		return rdx.ReplaceValues(vangogh_integration.GogBundleNameProperty, id, postInstallScript.bundleName)
	}

	return nil
}

func macOsPlaceUnpackedFiles(id string, ii *InstallInfo, downloadsList vangogh_integration.DownloadsList, gogFilenames map[string]string, rdx redux.Readable, unpackDir string, force bool) error {

	mpufa := nod.Begin(" placing unpacked files for %s...", id)
	defer mpufa.Done()

	installerPlaced := false

	for _, link := range downloadsList {

		var localFilename string
		if localFilename = gogFilenames[link.ManualUrl]; localFilename == "" {
			continue
		}

		if !isExecutable(localFilename, vangogh_integration.MacOS) {
			continue
		}

		// see the comment in macOsUnpackInstallers
		if link.DownloadType == vangogh_integration.Installer && installerPlaced && !force {
			continue
		}

		absUnpackedPayloadPath := filepath.Join(unpackDir, localFilename, relPayloadPath)
		if _, err := os.Stat(absUnpackedPayloadPath); os.IsNotExist(err) {
			return ErrMissingExtractedPayload
		}

		absBundlePath, err := originOsInstalledPath(id, ii, rdx)

		if err = vangoghPlaceUnpackedLinkPayload(localFilename, absUnpackedPayloadPath, absBundlePath); err != nil {
			return err
		}

		if link.DownloadType == vangogh_integration.Installer {
			installerPlaced = true
		}
	}

	return nil
}

func vangoghMacOsGetInventory(downloadsList vangogh_integration.DownloadsList, gogFilenames map[string]string, unpackDir string, force bool) ([]string, error) {

	mgia := nod.Begin(" creating inventory of unpacked files...")
	defer mgia.Done()

	filesMap := make(map[string]any)

	installerInventoried := false

	for _, link := range downloadsList {

		var localFilename string
		if localFilename = gogFilenames[link.ManualUrl]; localFilename == "" {
			continue
		}

		if !isExecutable(localFilename, vangogh_integration.MacOS) {
			continue
		}

		// see the comment in macOsUnpackInstallers
		if link.DownloadType == vangogh_integration.Installer && installerInventoried && !force {
			continue
		}

		absUnpackedPayloadPath := filepath.Join(unpackDir, localFilename, relPayloadPath)
		if _, err := os.Stat(absUnpackedPayloadPath); os.IsNotExist(err) {
			return nil, ErrMissingExtractedPayload
		}

		relUnpackedFiles, err := relWalkDir(absUnpackedPayloadPath)
		if err != nil {
			return nil, err
		}

		for _, ruf := range relUnpackedFiles {
			filesMap[ruf] = nil
		}

		if link.DownloadType == vangogh_integration.Installer {
			installerInventoried = true
		}

	}

	return slices.Sorted(maps.Keys(filesMap)), nil
}

func macOsPostInstallActions(id string,
	ii *InstallInfo,
	downloadsList vangogh_integration.DownloadsList,
	gogFilenames map[string]string,
	rdx redux.Readable,
	unpackDir string,
	force bool) error {

	mpia := nod.Begin(" running %s post-install actions for %s...", vangogh_integration.MacOS, id)
	defer mpia.Done()

	absBundlePaths := make(map[string]any)

	installerPostInstallActed := false

	for _, link := range downloadsList {

		var localFilename string
		if localFilename = gogFilenames[link.ManualUrl]; localFilename == "" {
			continue
		}

		if !isExecutable(localFilename, vangogh_integration.MacOS) {
			continue
		}

		// see the comment in macOsUnpackInstallers
		if link.DownloadType == vangogh_integration.Installer && installerPostInstallActed && !force {
			continue
		}

		downloadsDir := camino.GetAbs(vangogh_integration.Downloads)

		productDownloadsDir := filepath.Join(downloadsDir, id)

		absPostInstallScriptPath := PostInstallScriptPath(unpackDir, localFilename)

		pis, err := ParsePostInstallScript(absPostInstallScriptPath)
		if err != nil {
			return err
		}

		absBundlePath, err := originOsInstalledPath(id, ii, rdx)
		if err != nil {
			return err
		}

		absBundlePaths[absBundlePath] = nil

		if customCommands := pis.CustomCommands(); len(customCommands) > 0 {
			if err = macOsProcessPostInstallScript(customCommands, productDownloadsDir, absBundlePath); err != nil {
				return err
			}
		}

		if link.DownloadType == vangogh_integration.Installer {
			installerPostInstallActed = true
		}
	}

	for absBundlePath := range absBundlePaths {
		if err := macOsRemoveXattrs(absBundlePath); err != nil {
			return err
		}
	}

	return nil
}

func macOsRemoveXattrs(path string) error {

	mrxa := nod.Begin(" removing xattrs...")
	defer mrxa.Done()

	cmd := exec.Command("xattr", "-cr", path)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

func macOsProcessPostInstallScript(commands []string, productDownloadsDir, bundleAppPath string) error {

	pcca := nod.NewProgress(" processing post-install script...")
	defer pcca.Done()

	pcca.TotalInt(len(commands))

	for _, cmd := range commands {
		if after, ok := strings.CutPrefix(cmd, catCmdPfx); ok {
			if catCmdParts := strings.Split(after, " "); len(catCmdParts) == 3 {
				srcGlob := strings.Trim(strings.Replace(catCmdParts[0], "\"${pkgpath}\"", productDownloadsDir, 1), "\"")
				dstPath := strings.Trim(strings.Replace(catCmdParts[2], "${gog_full_path}", bundleAppPath, 1), "\"")
				if err := macOsCatFiles(srcGlob, dstPath); err != nil {
					return err
				}
			}
			pcca.Increment()
			continue
		}
		// at this point we've handled all known commands, so anything here would be unknown
		return ErrUnknownPostInstallCommand
	}
	return nil
}

func macOsCatFiles(srcGlob string, dstPath string) error {

	if srcGlob == "" {
		return ErrCatCommandSourceIsEmpty
	}
	if dstPath == "" {
		return ErrCatCommandDstPathIsEmpty
	}

	if matches, err := filepath.Glob(srcGlob); err == nil && len(matches) == 0 {
		return ErrNoFilesMatchSourceGlobPattern
	}

	_, srcFileGlob := filepath.Split(srcGlob)
	_, dstFilename := filepath.Split(dstPath)

	ecfa := nod.NewProgress(" cat downloads...%s into installed-apps...%s", srcFileGlob, dstFilename)
	defer ecfa.Done()

	dstDir, _ := filepath.Split(dstPath)
	if _, err := os.Stat(dstDir); os.IsNotExist(err) {
		if err = os.MkdirAll(dstDir, camino.DefaultFileMode); err != nil {
			return err
		}
	}

	dstFile, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	matches, err := filepath.Glob(srcGlob)
	if err != nil {
		return err
	}

	slices.Sort(matches)

	ecfa.TotalInt(len(matches))

	for _, match := range matches {

		var srcFile *os.File
		srcFile, err = os.Open(match)
		if err != nil {
			return err
		}

		if _, err = io.Copy(dstFile, srcFile); err != nil {
			_ = srcFile.Close()
			return err
		}

		ecfa.Increment()
		_ = srcFile.Close()

		if err = os.Remove(match); err != nil {
			return err
		}
	}

	return nil
}

func macOsReveal(path string) error {
	cmd := exec.Command("open", "-R", path)
	return cmd.Run()
}

func macOsFindGogGameInfo(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {

	absBundlePath, err := originOsInstalledPath(id, ii, rdx)
	if err != nil {
		return "", err
	}

	gogGameInfoFilename := strings.Replace(gog_integration.GogGameInfoFilenameTemplate, "{id}", id, 1)

	absGogGameInfoPath := filepath.Join(absBundlePath, relMacOsGogGameInfoDir, gogGameInfoFilename)

	if _, err = os.Stat(absGogGameInfoPath); err == nil {
		return absGogGameInfoPath, nil
	} else if os.IsNotExist(err) {
		// some GOG games put Contents/Resources in the top install location, not app bundle

		var absInstalledPath string
		absInstalledPath, err = originOsInstalledPath(id, ii, rdx)
		if err != nil {
			return "", err
		}

		absGogGameInfoPath = filepath.Join(absInstalledPath, relMacOsGogGameInfoDir, gogGameInfoFilename)
		if _, err = os.Stat(absGogGameInfoPath); err == nil {
			return absGogGameInfoPath, nil
		}
	} else {
		return "", err
	}

	return "", nil
}

func macOsFindBundleApp(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {

	absInstalledPath, err := originOsInstalledPath(id, ii, rdx)
	if err != nil {
		return "", err
	}

	if strings.HasSuffix(absInstalledPath, appBundleExt) {
		return absInstalledPath, nil
	}

	var matches []string
	if matches, err = filepath.Glob(filepath.Join(absInstalledPath, "*"+appBundleExt)); err == nil {
		if len(matches) == 1 {
			return matches[0], nil
		}
	}

	return "", ErrNoMacOsAppBundle
}

func macOsExecTaskGogGameInfo(absGogGameInfoPath string, gogGameInfo *gog_integration.GogGameInfo, task string, et *execTask) (*execTask, error) {

	pt, err := gogGameInfo.GetPlayTask(task)
	if err != nil {
		return nil, err
	}

	absGogGameInfoDir, _ := filepath.Split(absGogGameInfoPath)
	absExeRootDir := strings.TrimSuffix(absGogGameInfoDir, relMacOsGogGameInfoDir+"/")

	exePath := pt.Path
	// account for Windows-style relative paths, e.g. DOSBOX\DOSBOX.exe
	if parts := strings.Split(exePath, "\\"); len(parts) > 1 {
		exePath = filepath.Join(parts...)
	}

	absExePath := filepath.Join(absExeRootDir, exePath)

	et.title = pt.Name
	et.exe = absExePath
	et.workDir = filepath.Join(absExeRootDir, pt.WorkingDir)

	if pt.Arguments != "" {
		et.args = append(et.args, pt.Arguments)
	}

	return et, nil
}

func macOsExecTaskBundleApp(absBundleAppPath string, et *execTask) (*execTask, error) {

	et.exe = absBundleAppPath

	return et, nil
}

// macOsIsAppBundle reports whether path looks like an app bundle: a .app path,
// or a directory containing Contents/MacOS (covers extension-less bundles).
func macOsIsAppBundle(path string) bool {

	if strings.HasSuffix(path, appBundleExt) {
		return true
	}

	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return false
	}

	if info, err := os.Stat(filepath.Join(path, "Contents", "MacOS")); err != nil || !info.IsDir() {
		return false
	}

	return true
}

// macOsBundleExecutableName reads CFBundleExecutable from the bundle's Info.plist.
// Returns "" when the key is missing or empty.
func macOsBundleExecutableName(bundlePath string) (string, error) {

	plistPath := filepath.Join(bundlePath, "Contents", "Info.plist")
	if _, err := os.Stat(plistPath); err != nil {
		return "", err
	}

	out, err := exec.Command("plutil", "-extract", "CFBundleExecutable", "raw", plistPath).Output()
	if err != nil {
		return "", err
	}

	name := strings.TrimSpace(string(out))
	// A non-string CFBundleExecutable would come back as a JSON/XML blob.
	if strings.HasPrefix(name, "<") || strings.HasPrefix(name, "{") || strings.HasPrefix(name, "[") {
		return "", errors.New("CFBundleExecutable is not a string")
	}

	return name, nil
}

// macOsResolveBundleBinary resolves the executable inside an app bundle: CFBundleExecutable from Info.plist,
// falling back to the bundle's own name. The binary must resolve inside the
// bundle — subfolders OK, escapes (.. or symlinks) rejected.
func macOsResolveBundleBinary(bundlePath string) (string, error) {

	name, err := macOsBundleExecutableName(bundlePath)
	if err != nil {
		// Missing or unreadable Info.plist — fall back to the bundle's own name.
		name = ""
	}
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(bundlePath), appBundleExt)
	}
	if name == "" {
		return "", fmt.Errorf("cannot determine executable in bundle %s", bundlePath)
	}

	binaryPath := filepath.Join(bundlePath, "Contents", "MacOS", name)

	// Resolve symlinks — the binary must stay inside the bundle.
	realBinary, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		return "", fmt.Errorf("bundle executable not found in %s", bundlePath)
	}
	realBundle, err := filepath.EvalSymlinks(bundlePath)
	if err != nil {
		return "", fmt.Errorf("bundle not found: %s", bundlePath)
	}
	if !strings.HasPrefix(realBinary, realBundle+string(os.PathSeparator)) {
		return "", fmt.Errorf("bundle executable escapes the bundle: %s", binaryPath)
	}

	if info, err := os.Stat(realBinary); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("bundle executable not found in %s", bundlePath)
	}

	return binaryPath, nil
}

// isEnoexecError reports whether err is the ENOEXEC from a script without a shebang.
func isEnoexecError(err error) bool {
	return errors.Is(err, syscall.ENOEXEC) || strings.Contains(err.Error(), "exec format error")
}

// macOsExecTask launches a game on macOS: the Windows game runs under CrossOver,
// the native game runs directly. The .app bundle resolves to the binary inside it,
// the game starts in "/" for bundles, the exec bit self-heals for game-owned
// binaries, and scripts retry via /bin/sh.
func macOsExecTask(ii *InstallInfo, et *execTask, rdx redux.Readable) error {

	start := nod.Begin(progressFlavor(ii, et), et.title)
	defer start.Done()

	debugPrint(et)

	// Windows game: CrossOver (wine)
	if ii.OperatingSystem == vangogh_integration.Windows {

		absCxBinDir, err := macOsGetAbsCxBinDir(rdx)
		if err != nil {
			return err
		}

		absWineBinPath := filepath.Join(absCxBinDir, relWineFilename)

		var wineArgs []string
		if strings.HasSuffix(et.exe, ".lnk") {
			wineArgs = []string{"--start", et.exe}
		} else if et.wrapper != "" {
			wineArgs = []string{et.wrapper, et.exe}
		} else {
			wineArgs = []string{et.exe}
		}
		wineArgs = append(wineArgs, et.args...)
		wineArgs = append([]string{"--bottle", et.prefix}, wineArgs...)
		if et.workDir != "" {
			wineArgs = append([]string{"--workdir", et.workDir}, wineArgs...)
		}

		cmd := exec.Command(absWineBinPath, wineArgs...)
		if et.workDir != "" {
			cmd.Dir = et.workDir
		}
		cmd.Env = encodeEnv(et.env)
		if et.verbose {
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
		}
		return cmd.Run()
	}

	// Native macOS
	if et.exe == "" {
		return errors.New("macOS native launch requires a game exe")
	}

	if macOsIsAppBundle(et.exe) {
		binary, err := macOsResolveBundleBinary(et.exe)
		if err != nil {
			return err
		}
		et.exe = binary
		// LaunchServices starts apps in "/" and Mac games locate their data
		// through the bundle.
		et.workDir = "/"
	}

	// Game-owned binary: self-heal the exec bit
	info, err := os.Stat(et.exe)
	if err != nil {
		return fmt.Errorf("game executable not found: %s", et.exe)
	}
	if info.Mode().Perm()&0o111 == 0 {
		if err := os.Chmod(et.exe, info.Mode().Perm()|0o755); err != nil {
			return fmt.Errorf("game binary is not executable and chmod failed: %s (%v)", et.exe, err)
		}
	}

	program, args := wrapperArgs(et)

	buildCmd := func(exe string, cmdArgs []string) *exec.Cmd {
		cmd := exec.Command(exe, cmdArgs...)
		if et.workDir != "" {
			cmd.Dir = et.workDir
		}
		if et.verbose {
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
		}
		cmd.Env = encodeEnv(et.env)
		return cmd
	}

	err = buildCmd(program, args).Run()
	if err != nil && isEnoexecError(err) {
		// Shebang-less script: retry via /bin/sh
		err = buildCmd("/bin/sh", append([]string{program}, args...)).Run()
	}
	return err
}
