package cli

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/southern_light/wine_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/camino"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

func PrefixHandler(u *url.URL) error {

	q := u.Query()

	id := q.Get(vangogh_integration.UrlIdParameter)

	var langCode string
	if q.Has(vangogh_integration.UrlLanguageCodeParameter) {
		langCode = q.Get(vangogh_integration.UrlLanguageCodeParameter)
	}

	ii := &InstallInfo{
		OperatingSystem: vangogh_integration.Windows,
		LangCode:        langCode,
		force:           q.Has(vangogh_integration.UrlForceParameter),
	}

	et := new(execTask{
		exe:     q.Get(vangogh_integration.UrlExeParameter),
		verbose: q.Has(vangogh_integration.UrlVerboseParameter),
	})

	if q.Has(vangogh_integration.UrlEnvParameter) {
		et.env = strings.Split(q.Get(vangogh_integration.UrlEnvParameter), ",")
	}

	if q.Has(vangogh_integration.UrlArgParameter) {
		for arg := range strings.SplitSeq(q.Get(vangogh_integration.UrlArgParameter), ",") {
			et.args = append(et.args, strings.TrimPrefix(arg, "\\"))
		}
	}

	mod := q.Get(vangogh_integration.UrlModParameter)
	program := q.Get(vangogh_integration.UrlProgramParameter)
	installBinary := q.Get(vangogh_integration.UrlInstallBinaryParameter)

	return Prefix(id, ii, mod, program, installBinary, et)
}

func Prefix(id string, request *InstallInfo, mod, program, wineBinary string, et *execTask) error {

	rdx, err := redux.NewWriter(vangogh_integration.AbsReduxDir(), data.AllProperties()...)
	if err != nil {
		return err
	}

	ii, err := matchInstalledInfo(id, request, rdx)
	if err != nil {
		return err
	}

	absPrefixDir, err := data.AbsPrefixDir(id, ii.Origin, rdx)
	if err != nil {
		return err
	}

	et.prefix = absPrefixDir

	if et.exe != "" {
		et.title = filepath.Base(et.exe)
		return osExec(id, vangogh_integration.Windows, et, rdx)
	}

	if mod != "" {

		switch mod {
		case prefixModEnableRetina:
			if err = prefixModRetina(id, ii.Origin, false, rdx, et.verbose, ii.force); err != nil {
				return err
			}
		case prefixModDisableRetina:
			if err = prefixModRetina(id, ii.Origin, true, rdx, et.verbose, ii.force); err != nil {
				return err
			}
		}

	}

	if program != "" {

		if !slices.Contains(wine_integration.WinePrograms(), program) {
			return errors.New("unknown prefix WINE program " + program)
		}

		et.title = program
		et.exe = program

		if err = osExec(id, vangogh_integration.Windows, et, rdx); err != nil {
			return err
		}

	}

	if wineBinary != "" {
		if err = prefixInstallBinary(id, wineBinary, absPrefixDir, et, rdx); err != nil {
			return err
		}
	}

	return nil
}

func prefixInstallBinary(id string, wineBinary string, absPrefixDir string, et *execTask, rdx redux.Readable) error {

	if !slices.Contains(wine_integration.WineBinariesCodes(), wineBinary) {
		return errors.New("unknown WINE binary " + wineBinary)
	}

	var requestedWineBinary *wine_integration.Binary
	for _, binary := range wine_integration.OsWineBinaries {
		if binary.OS == vangogh_integration.Windows && binary.Code == wineBinary {
			requestedWineBinary = &binary
		}
	}

	if requestedWineBinary == nil {
		return errors.New("no match for WINE binary code " + wineBinary)
	}

	// This would only support direct download sources.
	// Currently all coded WINE binaries are direct download sources, so this if fine for now.
	wbFilename := path.Base(requestedWineBinary.DownloadUrl)

	binariesReleasesDir := camino.GetRel(vangogh_integration.Releases, vangogh_integration.Binaries)

	et.title = requestedWineBinary.String()
	et.exe = filepath.Join(binariesReleasesDir, wbFilename)

	if args, ok := wine_integration.WineBinariesCodesArgs[wineBinary]; ok {
		et.args = args
	}

	if _, err := os.Stat(et.exe); os.IsNotExist(err) {
		return errors.New("matched WINE binary not found, use setup-wine to download")
	}

	switch wineBinary {
	case wine_integration.DxEndUserRuntimeCode:

		originalName := et.title

		dxSetupDir, _ := filepath.Split(wine_integration.DxSetupPath)
		absDxUnpackDir := filepath.Join(absPrefixDir, prefixRelDriveCDir, dxSetupDir)

		if _, err := os.Stat(absDxUnpackDir); err == nil {
			if err = os.RemoveAll(absDxUnpackDir); err != nil {
				return err
			}
		}

		et.title = "extract: " + originalName

		// extract to {prefix}/drive_c/DirectX
		if err := osExec(id, vangogh_integration.Windows, et, rdx); err != nil {
			return err
		}

		// Set execTask to run DXSetup.exe on func exit
		et.exe = filepath.Join(absPrefixDir, prefixRelDriveCDir, wine_integration.DxSetupPath)
		et.args = wine_integration.DxSetupArgs
		et.title = "install: " + originalName

	default:
		// do nothing
	}

	return osExec(id, vangogh_integration.Windows, et, rdx)
}

func prefixModRetina(id string, origin data.Origin, revert bool, rdx redux.Writeable, verbose, force bool) error {

	mpa := nod.Begin("modding retina in prefix for %s...", id)
	defer mpa.Done()

	if vangogh_integration.CurrentOs() != vangogh_integration.MacOS {
		mpa.EndWithResult("retina prefix mod is only applicable to %s", vangogh_integration.MacOS)
		return nil
	}

	absPrefixDir, err := data.AbsPrefixDir(id, origin, rdx)
	if err != nil {
		return err
	}

	absDriveCroot := filepath.Join(absPrefixDir, prefixRelDriveCDir)

	regFilename := retinaOnFilename
	regContent := retinaOnReg
	if revert {
		regFilename = retinaOffFilename
		regContent = retinaOffReg
	}

	absRegPath := filepath.Join(absDriveCroot, regFilename)
	if _, err = os.Stat(absRegPath); os.IsNotExist(err) || (err == nil && force) {
		if err = createRegFile(absRegPath, regContent); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	et := &execTask{
		exe:     regeditBin,
		workDir: absDriveCroot,
		prefix:  absPrefixDir,
		args:    []string{absRegPath},
		verbose: verbose,
	}

	switch vangogh_integration.CurrentOs() {
	case vangogh_integration.MacOS:
		if err = macOsWineExecTask(id, et); err != nil {
			return err
		}
	default:
		// do nothing
		return nil
	}
	return nil
}

func createRegFile(absPath string, content []byte) error {

	regFile, err := os.Create(absPath)
	if err != nil {
		return err
	}
	defer regFile.Close()

	if _, err = io.Copy(regFile, bytes.NewReader(content)); err != nil {
		return err
	}

	return nil
}
