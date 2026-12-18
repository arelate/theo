package cli

import (
	"maps"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/arelate/southern_light/vangogh_integration"
	"github.com/arelate/theo/data"
	"github.com/boggydigital/nod"
	"github.com/boggydigital/redux"
)

var osEnvDefaults = map[vangogh_integration.OperatingSystem][]string{
	vangogh_integration.MacOS: {
		"CX_GRAPHICS_BACKEND=d3dmetal", // other values: dxmt, dxvk, wined3d
		"WINED3DMETAL=1",
		"WINEMSYNC=1",
		"WINEESYNC=0",
		"ROSETTA_ADVERTISE_AVX=1",
		"D3DM_ENABLE_METALFX=1",
		"DXMT_ENABLE_NVEXT=1",
		// "MTL_HUD_ENABLED=1", // not a candidate for default value, adding for reference
		// "FEX_X87REDUCEDPRECISION=1", // not a candidate for default value, adding for reference
	},
}

func LaunchOptionsHandler(u *url.URL) error {

	q := u.Query()

	id := q.Get(vangogh_integration.UrlIdParameter)

	ii := new(InstallInfo{
		OperatingSystem: vangogh_integration.ParseOperatingSystem(q.Get(vangogh_integration.UrlOperatingSystemParameter)),
		LangCode:        q.Get(vangogh_integration.UrlLanguageCodeParameter),
	})

	et := new(execTask{
		exe:             q.Get(vangogh_integration.UrlExeParameter),
		wrapper:         q.Get(vangogh_integration.UrlWrapperParameter),
		egsAuthPassword: q.Has(vangogh_integration.UrlEgsAuthPassword),
	})

	if q.Has(vangogh_integration.UrlEnvParameter) {
		et.env = decodeEnv(strings.Split(q.Get(vangogh_integration.UrlEnvParameter), ","))
	}

	if q.Has(vangogh_integration.UrlArgParameter) {
		for arg := range strings.SplitSeq(q.Get(vangogh_integration.UrlArgParameter), ",") {
			et.args = append(et.args, strings.TrimPrefix(arg, "\\"))
		}
	}

	reset := q.Has(vangogh_integration.UrlResetParameter)

	return LaunchOptions(id, ii, et, reset)
}

func LaunchOptions(id string, request *InstallInfo, et *execTask, reset bool) error {

	loa := nod.Begin("setting launch options for %s...", id)
	defer loa.Done()

	rdx, err := redux.NewWriter(vangogh_integration.AbsReduxDir(), data.AllProperties()...)
	if err != nil {
		return err
	}

	ii, err := matchInstalledInfo(id, request, rdx)
	if err != nil {
		return err
	}

	appOsLangCode := data.AppOsLangCode(id, ii.OperatingSystem, ii.LangCode)

	if reset {
		if err = rdx.CutKeys(data.LaunchOptionsExeProperty, appOsLangCode); err != nil {
			return err
		}

		if err = rdx.CutKeys(data.LaunchOptionsWrapperProperty, appOsLangCode); err != nil {
			return err
		}

		if err = rdx.CutKeys(data.LaunchOptionsEgsAuthPasswordProperty, appOsLangCode); err != nil {
			return err
		}

		if err = rdx.CutKeys(data.LaunchOptionsArgProperty, appOsLangCode); err != nil {
			return err
		}

		if err = rdx.ReplaceValues(data.LaunchOptionsEnvProperty, appOsLangCode, osEnvDefaults[vangogh_integration.CurrentOs()]...); err != nil {
			return err
		}
	}

	if et.exe != "" {
		if _, err = os.Stat(et.exe); err != nil {
			return err
		}
		if err = rdx.ReplaceValues(data.LaunchOptionsExeProperty, appOsLangCode, et.exe); err != nil {
			return err
		}
	}

	if et.wrapper != "" {
		if err = rdx.ReplaceValues(data.LaunchOptionsWrapperProperty, appOsLangCode, et.wrapper); err != nil {
			return err
		}
	}

	if et.egsAuthPassword {
		if err = rdx.ReplaceValues(data.LaunchOptionsEgsAuthPasswordProperty, appOsLangCode, vangogh_integration.TrueValue); err != nil {
			return err
		}
	}

	if len(et.args) > 0 {
		if err = rdx.ReplaceValues(data.LaunchOptionsArgProperty, appOsLangCode, et.args...); err != nil {
			return err
		}
	}

	if len(et.env) > 0 {

		var newEnvs []string

		if curEnv, ok := rdx.GetAllValues(data.LaunchOptionsEnvProperty, appOsLangCode); ok {
			newEnvs = mergeEnv(curEnv, encodeEnv(et.env))
		} else {
			newEnvs = encodeEnv(et.env)
		}

		if err = rdx.ReplaceValues(data.LaunchOptionsEnvProperty, appOsLangCode, newEnvs...); err != nil {
			return err
		}
	}

	return nil
}

func mergeEnv(env1 []string, env2 []string) []string {
	de1, de2 := decodeEnv(env1), decodeEnv(env2)
	maps.Copy(de1, de2)
	return encodeEnv(de1)
}

func decodeEnv(env []string) map[string]string {
	de := make(map[string]string, len(env))
	for _, e := range env {
		if k, v, ok := strings.Cut(e, "="); ok {
			de[k] = v
		}
	}
	return de
}

func encodeEnv(de map[string]string) []string {
	keys := make([]string, 0, len(de))
	for k := range de {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ee := make([]string, 0, len(de))
	for _, k := range keys {
		ee = append(ee, k+"="+de[k])
	}
	return ee
}
