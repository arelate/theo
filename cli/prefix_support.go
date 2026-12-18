package cli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/arelate/southern_light/gog_integration"
	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/camino"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

const (
	innoSetupVerySilentArg        = "/VERYSILENT"
	innoSetupNoRestartArg         = "/NORESTART"
	innoSetupCloseApplicationsArg = "/CLOSEAPPLICATIONS"
	innoSetupDirArgTemplate       = "/DIR={dir}"
)

const lnkGlob = "*.lnk"

const prefixRelDriveCDir = "drive_c"

func prefixInit(id string, origin data.Origin, rdx redux.Readable, verbose bool) error {

	cpa := nod.Begin("initializing prefix for %s...", id)
	defer cpa.Done()

	absPrefixDir, err := data.AbsPrefixDir(id, origin, rdx)
	if err != nil {
		return err
	}

	switch vangogh_integration.CurrentOs() {
	case vangogh_integration.MacOS:
		return macOsInitPrefix(absPrefixDir, verbose)
	case vangogh_integration.Linux:
		return linuxInitPrefix(absPrefixDir, verbose)
	default:
		return vangogh_integration.CurrentOs().ErrUnsupported()
	}
}

func prefixTempUnpackDir(id string, origin data.Origin, rdx redux.Readable) (string, error) {
	absPrefixDir, err := data.AbsPrefixDir(id, origin, rdx)
	if err != nil {
		return "", err
	}
	return filepath.Join(absPrefixDir, prefixRelDriveCDir, "Temp", id), nil
}

func prefixRunInstallers(id string, ii *InstallInfo, localFilenames []string, rdx redux.Readable, unpackDir string) error {

	puia := nod.Begin(" running %s installers for %s-%s...", id, vangogh_integration.Windows, ii.LangCode)
	defer puia.Done()

	downloadsDir := camino.GetAbs(vangogh_integration.Downloads)

	absPrefixDir, err := data.AbsPrefixDir(id, ii.Origin, rdx)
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
		prefixDstDir := filepath.Join("C:", "Temp", id, localFilename)

		innoSetupDirArg := strings.Replace(innoSetupDirArgTemplate, "{dir}", prefixDstDir, 1)

		et := &execTask{
			title:   localFilename,
			exe:     absInstallerPath,
			workDir: downloadsDir,
			prefix:  absPrefixDir,
			args: []string{
				innoSetupVerySilentArg,
				innoSetupNoRestartArg,
				innoSetupCloseApplicationsArg,
				innoSetupDirArg},
			env:     decodeEnv(ii.Env),
			verbose: ii.verbose,
		}

		if err = osPrepareExecTask(id, ii, et, nil, new(runOptions), rdx); err != nil {
			return err
		}
		if err = osExec(ii, et, rdx); err != nil {
			return err
		}
	}

	return nil
}

func prefixPlaceUnpackedFiles(id string, ii *InstallInfo, localFilenames []string, rdx redux.Readable, unpackDir string) error {

	pufa := nod.Begin(" placing unpacked files for %s...", id)
	defer pufa.Done()

	for _, localFilename := range localFilenames {

		if !isExecutable(localFilename, vangogh_integration.Windows) {
			continue
		}

		absUnpackedPath := filepath.Join(unpackDir, localFilename)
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

func prefixFindGlobFile(id string, ii *InstallInfo, rdx redux.Readable, globPattern string) (string, error) {

	installedAppDir, err := originOsInstalledPath(id, ii, rdx)
	if err != nil {
		return "", err
	}

	matches, err := filepath.Glob(filepath.Join(installedAppDir, globPattern))
	if err != nil {
		return "", err
	}

	filteredMatches := make([]string, 0, len(matches))
	for _, match := range matches {
		if _, filename := filepath.Split(match); strings.HasPrefix(filename, ".") {
			continue
		}
		filteredMatches = append(filteredMatches, match)
	}

	if len(filteredMatches) == 1 {

		if _, err = os.Stat(filteredMatches[0]); err == nil {
			return filteredMatches[0], nil
		} else if os.IsNotExist(err) {
			return "", nil
		} else {
			return "", err
		}

	}

	return "", nil
}

func prefixFindGogGameInfo(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {
	fpggi := nod.Begin(" finding goggame-%s.info...", id)
	defer fpggi.Done()

	return prefixFindGlobFile(id, ii, rdx, strings.Replace(gog_integration.GogGameInfoFilenameTemplate, "{id}", id, -1))
}

func prefixFindGogGamesLnk(id string, ii *InstallInfo, rdx redux.Readable) (string, error) {
	fpl := nod.Begin(" finding .lnk...")
	defer fpl.Done()

	return prefixFindGlobFile(id, ii, rdx, lnkGlob)
}
