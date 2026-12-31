package domain

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

//go:embed playground_profiles.json
var playgroundProfileJSON []byte

type playgroundProfileSpec struct {
	In     []string              `json:"in"`
	Out    []string              `json:"out"`
	Params []playgroundParamSpec `json:"params"`
}

type playgroundParamSpec struct {
	Key     string   `json:"key"`
	Options []string `json:"options,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
}

func (p playgroundParamSpec) clampNumber(value float64) float64 {
	minValue, maxValue := 0.0, float64(maxPlaygroundParamNumber)
	if p.Min != nil {
		minValue = *p.Min
	}
	if p.Max != nil {
		maxValue = *p.Max
	}
	return min(max(value, minValue), maxValue)
}

var allowedPlaygroundProfiles = loadPlaygroundProfiles()

func loadPlaygroundProfiles() map[string]playgroundProfileSpec {
	var profiles map[string]playgroundProfileSpec
	if err := json.Unmarshal(playgroundProfileJSON, &profiles); err != nil {
		panic(fmt.Errorf("invalid embedded Playground profile contract: %w", err))
	}
	return profiles
}

var playgroundCacheTTL = func() playgroundParamSpec {
	params := allowedPlaygroundProfiles["cache@1"].Params
	return params[slices.IndexFunc(params, func(param playgroundParamSpec) bool { return param.Key == "ttlMs" })]
}()

// PlaygroundProfileGuidance renders the same ports and parameters checked by the validators.
func PlaygroundProfileGuidance() (ports, params string) {
	portNames := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}

	refs := slices.Sorted(maps.Keys(allowedPlaygroundProfiles))
	portLines := make([]string, 0, len(refs))
	paramLines := make([]string, 0, len(refs))
	for _, ref := range refs {
		profile := allowedPlaygroundProfiles[ref]
		portLines = append(portLines, fmt.Sprintf("%s(%s → %s)", ref, portNames(profile.In), portNames(profile.Out)))
		fields := make([]string, 0, len(profile.Params))
		for _, param := range profile.Params {
			field := param.Key
			if len(param.Options) > 0 {
				field += "[" + strings.Join(param.Options, "|") + "]"
			}
			if param.Min != nil && param.Max != nil {
				field += fmt.Sprintf("(%g-%g)", *param.Min, *param.Max)
			}
			fields = append(fields, field)
		}
		paramLines = append(paramLines, ref+"("+strings.Join(fields, ",")+")")
	}
	return "Allowed ports per profileRef (in → out): " + strings.Join(portLines, "; ") + ".",
		"Allowed params per profileRef (use ONLY listed enum values): " + strings.Join(paramLines, "; ") + "."
}
