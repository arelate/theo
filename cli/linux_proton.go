package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/southern_light/wine_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/camino"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

const exeExt = ".exe"

const (
	relSteamAppsCommonPath        = "Steam/steamapps/common"
	relSteamCompatibilityToolPath = "Steam/compatibilitytools.d"
)

// osPrepareProton resolves the proton runtime and creates the umu config for a
// Windows game on Linux. The umu-run binary is resolved in the exec point.
func osPrepareProton(id string, et *execTask, run *runOptions, rdx redux.Readable) error {

	absProtonPath, err := linuxProtonRuntimePath(run, rdx)
	if err != nil {
		return err
	}

	et.protonPath = absProtonPath

	// Wrapper: the game exe is passed to the wrapper as its first argument
	umuExePath, umuArgs := wrapperArgs(et)

	umuCfg := &UmuConfig{
		GogId:   id,
		Prefix:  et.prefix,
		Proton:  absProtonPath,
		ExePath: umuExePath,
		Args:    umuArgs,
	}

	absUmuConfigPath, err := createUmuConfig(umuCfg, rdx)
	if err != nil {
		return err
	}

	et.umuConfigPath = absUmuConfigPath

	et.env = composeEnv(nil, et.env, run.protonOptions)

	return nil
}

func linuxInitPrefix(absPrefixDir string, _ bool) error {
	lipa := nod.Begin(" initializing prefix...")
	defer lipa.Done()

	if _, err := os.Stat(absPrefixDir); os.IsNotExist(err) {
		if err = os.MkdirAll(absPrefixDir, camino.DefaultFileMode); err != nil {
			return err
		}
	}

	return nil
}

func linuxProtonRuntimePath(run *runOptions, rdx redux.Readable) (string, error) {

	if run.steamProtonRuntime != "" {

		udhd, err := vangogh_integration.UserDataHomeDir()
		if err != nil {
			return "", err
		}

		absCompatibilityToolPath := filepath.Join(udhd, relSteamCompatibilityToolPath, wine_integration.SteamProtonDirectories[run.steamProtonRuntime])
		if _, err = os.Stat(absCompatibilityToolPath); err == nil {
			return absCompatibilityToolPath, nil
		}

		absSteamAppsCommonPath := filepath.Join(udhd, relSteamAppsCommonPath, wine_integration.SteamProtonDirectories[run.steamProtonRuntime])
		if _, err = os.Stat(absSteamAppsCommonPath); err == nil {
			return absSteamAppsCommonPath, nil
		}

		return "", errors.New("steam proton runtime not found")
	} else {
		return data.ProtonLatestReleasePath(run.protonRuntime, rdx)
	}
}
