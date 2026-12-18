package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/arelate/southern_light/gog_integration"
	"github.com/arelate/southern_light/mojosetup_integration"
	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/camino"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

const (
	relLinuxGogGameInfoDir = "game"
	linuxStartShFilename   = "start.sh"
	shExt                  = ".sh"
	relExtractedDataPath   = "data/noarch"
)

const innoextractBinaryFn = "innoextract"

func linuxUnpackInstallers(id string, localFilenames []string, unpackDir string) error {

	luida := nod.Begin("unpacking %s installers for %s...", vangogh_integration.Linux, id)
	defer luida.Done()

	for _, localFilename := range localFilenames {

		if !isExecutable(localFilename, vangogh_integration.Linux) {
			continue
		}

		downloadsDir := camino.GetAbs(vangogh_integration.Downloads)
		linkInstallerPath := filepath.Join(downloadsDir, id, localFilename)

		absUnpackDir := filepath.Join(unpackDir, localFilename)

		if err := linuxExtractInstallerData(linkInstallerPath, absUnpackDir); err != nil {
			return err
		}
	}

	return nil
}

func linuxExtractInstallerData(linkInstallerPath, absUnpackDir string) error {

	_, filename := filepath.Split(linkInstallerPath)

	leida := nod.Begin(" extracting %s data...", filename)
	defer leida.Done()

	if err := mojosetup_integration.Extract(new(mojosetup_integration.Options{Src: linkInstallerPath, Dst: absUnpackDir, Data: true})); err != nil {
		return err
	}

	absDataPath := filepath.Join(absUnpackDir, mojosetup_integration.DataFn)

	return unzip(absDataPath, absUnpackDir)
}

func linuxUnpackWindowsInstallers(id string, ii *InstallInfo, localFilenames []string, rdx redux.Readable, unpackDir string) error {

	absInnoextractBinaryPath, err := data.InnoextractLatestReleasePath(innoextractBinaryFn, rdx)
	if err != nil {
		return err
	}

	switch ii.NoInnoextract {
	case true:
		absInnoextractBinaryPath = ""
	default:
		// do nothing
	}

	switch absInnoextractBinaryPath {
	case "":
		return prefixRunInstallers(id, ii, localFilenames, rdx, unpackDir)
	default:
		return linuxInnoextractInstallers(id, ii, localFilenames, unpackDir, absInnoextractBinaryPath)
	}
}

func linuxInnoextractInstallers(id string, ii *InstallInfo, localFilenames []string, unpackDir, innoextractPath string) error {

	liia := nod.Begin(" innoextract %s installers for %s-%s...", id, vangogh_integration.Windows, ii.LangCode)
	defer liia.Done()

	downloadsDir := camino.GetAbs(vangogh_integration.Downloads)

	for _, localFilename := range localFilenames {

		if !isExecutable(localFilename, vangogh_integration.Windows) {
			continue
		}

		absDstDir := filepath.Join(unpackDir, localFilename)
		if _, err := os.Stat(absDstDir); os.IsNotExist(err) {
			if err = os.MkdirAll(absDstDir, camino.DefaultFileMode); err != nil {
				return err
			}
		}

		absInstallerPath := filepath.Join(downloadsDir, id, localFilename)
		absUnpackDir := filepath.Join(unpackDir, localFilename)

		if err := nixInnoextract(innoextractPath, absInstallerPath, absUnpackDir); err != nil {
			return err
		}
	}

	return nil
}
func linuxPlaceUnpackedFiles(id string, ii *InstallInfo, localFilenames []string, rdx redux.Readable, unpackDir string) error {

	lufa := nod.Begin(" placing unpacked files for %s...", id)
	defer lufa.Done()

	for _, localFilename := range localFilenames {

		if !isExecutable(localFilename, vangogh_integration.Linux) {
			continue
		}

		absUnpackedPath := filepath.Join(unpackDir, localFilename, relExtractedDataPath)
		if _, err := os.Stat(absUnpackedPath); os.IsNotExist(err) {
			return ErrMissingExtractedPayload
		}

		installedAppPath, err := originOsInstalledPath(id, ii, rdx)

		if err = vangoghPlaceUnpackedLinkPayload(localFilename, absUnpackedPath, installedAppPath); err != nil {
			return err
		}
	}

	return nil
}

func chmodExecutable(path string) error {

	cea := nod.Begin(" setting executable attribute...")
	defer cea.Done()

	// chmod +x path/to/file
	cmd := exec.Command("chmod", "+x", path)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

func linuxReveal(path string) error {
	cmd := exec.Command("xdg-open", path)
	return cmd.Run()
}

// linuxExecTask launches a game on Linux: native, SteamRT (native or Windows),
// or plain Proton (Windows game).
func linuxExecTask(ii *InstallInfo, et *execTask, rdx redux.Readable) error {

	start := nod.Begin(progressFlavor(ii, et), et.title)
	defer start.Done()

	debugPrint(et)

	if et.steamRt != nil {

		if et.exe == "" {
			return errors.New("steam runtime launch requires a game exe")
		}

		// SteamRT: native or Windows (Proton + SteamRT)
		program, args := wrapperArgs(et)

		srtArgs := []string{"--verb=waitforexitandrun", "--"}
		if ii.OperatingSystem == vangogh_integration.Windows {
			srtArgs = append(srtArgs, filepath.Join(et.protonPath, "proton"), "waitforexitandrun")
		}
		srtArgs = append(srtArgs, program)
		srtArgs = append(srtArgs, args...)

		cmd := exec.Command(et.steamRt.absEntryPoint, srtArgs...)
		if et.workDir != "" {
			cmd.Dir = et.workDir
		}
		cmd.Env = encodeEnv(et.env)

		if ii.OperatingSystem == vangogh_integration.Windows {
			// stdout goes to the terminal in verbose mode and is discarded otherwise.
			// stderr goes to the wine log
			logFile, err := os.OpenFile(et.wineLogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if err != nil {
				cmd.Stderr = os.Stderr
			} else {
				defer logFile.Close()
				cmd.Stderr = logFile
			}
			if et.verbose {
				cmd.Stdout = os.Stdout
			}
		} else if et.verbose {
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
		}

		return cmd.Run()
	}

	// Plain Proton: Windows game on Linux via umu
	if ii.OperatingSystem == vangogh_integration.Windows {
		absUmuRunPath, err := data.UmuRunLatestReleasePath(rdx)
		if err != nil {
			return err
		}

		cmd := exec.Command(absUmuRunPath, "--config", et.umuConfigPath)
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

	// Native Linux
	program, args := wrapperArgs(et)

	cmd := exec.Command(program, args...)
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

func linuxFindStartSh(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {

	absInstalledPath, err := originOsInstalledPath(id, ii, rdx)
	if err != nil {
		return "", err
	}

	absStartShPath := filepath.Join(absInstalledPath, linuxStartShFilename)
	if _, err = os.Stat(absStartShPath); err == nil {
		return absStartShPath, nil
	} else if os.IsNotExist(err) {
		var matches []string
		if matches, err = filepath.Glob(filepath.Join(absInstalledPath, "*", linuxStartShFilename)); err == nil && len(matches) > 0 {
			return matches[0], nil
		}
	}

	return "", errors.New("cannot locate start.sh for " + id)
}

func nixFreeSpace(path string) (int64, error) {

	dfPath, err := exec.LookPath("df")
	if err != nil {
		return -1, err
	}

	buf := bytes.NewBuffer(nil)
	dfCmd := exec.Command(dfPath, "-Pk", path)
	dfCmd.Stdout = buf

	if err = dfCmd.Run(); err != nil {
		return -1, err
	}

	var lines []string
	if lines = strings.Split(buf.String(), "\n"); len(lines) < 2 {
		return -1, errors.New("unsupported df output lines format")
	}

	values := make([]string, 0, 5)
	for val := range strings.SplitSeq(lines[1], " ") {
		if val == "" {
			continue
		}
		values = append(values, val)
	}

	if len(values) < 4 {
		return -1, errors.New("unsupported df output values format")
	}

	var abi int64
	// When both the -k and -P options are specified, the following header line shall be written (in the POSIX locale):
	//"Filesystem 1024-blocks Used Available Capacity Mounted on\n"
	if abi, err = strconv.ParseInt(values[3], 10, 64); err == nil {
		return abi * 1024, nil
	} else {
		return -1, err
	}
}

func nixInnoextract(iePath string, absSrc string, absDst string) error {

	_, filename := filepath.Split(absSrc)

	mia := nod.Begin(" - innoextract %s...", filename)
	defer mia.Done()

	args := []string{absSrc, "-d", absDst}

	ieCmd := exec.Command(iePath, args...)
	return ieCmd.Run()
}

func linuxFindGogGameInfo(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {

	absInstalledPath, err := originOsInstalledPath(id, ii, rdx)
	if err != nil {
		return "", err
	}

	gogGameInfoFilename := strings.Replace(gog_integration.GogGameInfoFilenameTemplate, "{id}", id, 1)

	absGogGameInfoPath := filepath.Join(absInstalledPath, relLinuxGogGameInfoDir, gogGameInfoFilename)

	if _, err = os.Stat(absGogGameInfoPath); err == nil {
		return absGogGameInfoPath, nil
	} else if os.IsNotExist(err) {
		return "", nil
	} else {
		return "", err
	}
}

func linuxExecTaskGogGameInfo(absGogGameInfoPath string, gogGameInfo *gog_integration.GogGameInfo, task string, et *execTask) (*execTask, error) {

	pt, err := gogGameInfo.GetPlayTask(task)
	if err != nil {
		return nil, err
	}

	absGogGameInfoDir, _ := filepath.Split(absGogGameInfoPath)

	exePath := pt.Path
	// account for Windows-style relative paths, e.g. DOSBOX\DOSBOX.exe
	if parts := strings.Split(exePath, "\\"); len(parts) > 1 {
		exePath = filepath.Join(parts...)
	}

	absExePath := filepath.Join(absGogGameInfoDir, exePath)

	et.title = pt.Name
	et.exe = absExePath
	et.workDir = filepath.Join(absGogGameInfoDir, pt.WorkingDir)

	if pt.Arguments != "" {
		et.args = append(et.args, pt.Arguments)
	}

	return et, nil
}

func linuxExecTaskStartSh(absStartShPath string, et *execTask) (*execTask, error) {

	et.exe = absStartShPath

	return et, nil
}
