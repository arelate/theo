package cli

import (
	"errors"
	"net/url"
	"path/filepath"

	"github.com/arelate/southern_light/egs_integration"
	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

const (
	defaulEpicUsername   = "epicusername"
	defaultEpicUserId    = "epicuserid"
	defaultEpicSandboxId = "epicsandboxid"
)

func PresetLaunchOptionsHandler(u *url.URL) error {

	q := u.Query()

	id := q.Get(vangogh_integration.UrlIdParameter)

	ii := new(InstallInfo{
		OperatingSystem: vangogh_integration.ParseOperatingSystem(q.Get(vangogh_integration.UrlOperatingSystemParameter)),
		LangCode:        q.Get(vangogh_integration.UrlLanguageCodeParameter),
	})

	rdx, err := redux.NewWriter(vangogh_integration.AbsReduxDir(), data.AllProperties()...)
	if err != nil {
		return err
	}

	return PresetLaunchOptions(id, ii, rdx)
}

func PresetLaunchOptions(id string, request *InstallInfo, rdx redux.Writeable) error {

	ploa := nod.Begin("presetting launch options...")
	defer ploa.Done()

	ii, err := matchInstalledInfo(id, request, rdx)
	if errors.Is(err, ErrInstallInfoNotFound) {
		ploa.EndWithResult("install info not found")
		return nil
	} else if err != nil {
		return err
	}

	originData, err := originGetData(id, ii, rdx, false)
	if err != nil {
		return err
	}

	et := new(execTask)
	if et, err = originGetExecTask(id, ii, originData, et, rdx); err != nil {
		return err
	}

	switch id {
	case "1456460669":
		// Baldur's Gate 3
		return presetBaldursGate3Exe(id, ii, et)
	case "241300":
		// Card City Nights 2
		return fixSteamAppId(id, ii, rdx, false)
	case "3035120":
		// Is This Seat Taken?
		return fixSteamAppId(id, ii, rdx, false)
	case "Heather":
		// Red Dead Redemption 2
		// TODO: Ensure wrapper is actually present in the game installation folder
		// https://github.com/BananaWorks07/heroic-epic-integration
		et.wrapper = "EpicGamesLauncher.exe"
		et.egsAuthPassword = true
		return presetEpicStandaloneMode(id, ii, et)
	default:
		// do nothing
	}

	switch ii.Origin {
	case data.EpicGamesOrigin:
		return presetEpicStandaloneMode(id, ii, et)
	default:
		// do nothing
	}

	ploa.EndWithResult("no preset found for " + id)

	return nil
}

func presetBaldursGate3Exe(id string, ii *InstallInfo, et *execTask) error {
	switch ii.OperatingSystem {
	case vangogh_integration.MacOS:
		dir, fn := filepath.Split(et.exe)
		if fn == "Baldur's Gate 3" {
			et.exe = filepath.Join(dir, "Baldur's Gate 3 GOG")
		}
	default:
		// do nothing
	}

	return LaunchOptions(id, ii, et, false)
}

func presetEpicStandaloneMode(appName string, ii *InstallInfo, et *execTask) error {

	args := []string{
		"-epicapp=" + appName,
		"-AUTH_LOGIN=unused",
		"-AUTH_TYPE=exchangecode",
		"-epicenv=Prod",
		"-EpicPortal",
		"-epiclocale=en",
	}

	epicUsername := defaulEpicUsername
	epicUserId := defaultEpicUserId
	epicSandboxId := defaultEpicSandboxId

	client, err := egs_integration.GetClient()
	if err != nil {
		return err
	}

	ptr, err := egs_integration.VerifyToken(client)
	if err != nil {
		return err
	}

	epicUsername = ptr.DisplayName
	epicUserId = ptr.AccountId

	args = append(args,
		"-epicusername="+epicUsername,
		"-epicuserid="+epicUserId)

	gameAssets, err := egs_integration.ReadLocalGameAssets(ii.OperatingSystem)
	if err != nil {
		return err
	}

	for _, ga := range gameAssets {
		if ga.AppName == appName {
			epicSandboxId = ga.Namespace
			break
		}
	}

	args = append(args, "-epicsandboxid="+epicSandboxId)

	et.args = append(et.args, args...)

	return LaunchOptions(appName, ii, et, false)
}
