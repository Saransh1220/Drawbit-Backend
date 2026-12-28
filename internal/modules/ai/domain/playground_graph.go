package domain

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	PlaygroundScenarioVersion = 2

	ToolProposePlayground      = "propose_playground"
	ToolMapPlaygroundSelection = "map_playground_selection"
	ToolProposePlaygroundPatch = "propose_playground_patch"

	MaxPlaygroundNodes     = 64
	MaxPlaygroundEdges     = 128
	MaxPlaygroundFaults    = 32
	MaxPlaygroundOps       = 64
	MaxPlaygroundIDLen     = 64
	MaxPlaygroundLabelLen  = 80
	MaxPlaygroundAssumpt   = 8
	MaxPlaygroundAssumptLn = 160

	maxPlaygroundParamNumber = 3_600_000
)

type playgroundPortSet struct {
	In  map[string]bool
	Out map[string]bool
}

var allowedPlaygroundProfiles = map[string]playgroundPortSet{
	"workload_source@1": {In: map[string]bool{}, Out: map[string]bool{"out": true}},
	"router@1":          {In: map[string]bool{"in": true}, Out: map[string]bool{"out": true, "error": true}},
	"server@1":          {In: map[string]bool{"in": true}, Out: map[string]bool{"out": true, "error": true}},
	"queue@1":           {In: map[string]bool{"in": true}, Out: map[string]bool{"out": true, "dead_letter": true}},
	"worker@1":          {In: map[string]bool{"in": true}, Out: map[string]bool{"out": true, "dead_letter": true}},
	"database@1":        {In: map[string]bool{"in": true}, Out: map[string]bool{"out": true, "error": true}},
	"cache@1":           {In: map[string]bool{"in": true}, Out: map[string]bool{"hit": true, "miss": true, "error": true}},
	"external@1":        {In: map[string]bool{"in": true}, Out: map[string]bool{"out": true, "error": true}},
	"decision@1":        {In: map[string]bool{"in": true}, Out: map[string]bool{"true": true, "false": true}},
	"sink@1":            {In: map[string]bool{"in": true}, Out: map[string]bool{}},
}

var allowedPlaygroundParamKeys = map[string]map[string]bool{
	"workload_source@1": {"mode": true, "ratePerSec": true, "rampEndRatePerSec": true, "burstSize": true, "burstIntervalMs": true, "durationMs": true, "payloadSizeClass": true, "requestClass": true, "keySpaceSize": true},
	"router@1":          {"strategy": true, "noHealthyPolicy": true},
	"server@1":          {"replicas": true, "concurrencyPerReplica": true, "serviceTimeMs": true, "queueCapacity": true, "overloadPolicy": true, "quotaPerSecond": true, "timeoutMs": true, "errorRate": true},
	"queue@1":           {"capacity": true, "fullPolicy": true, "ackTimeoutMs": true, "maxDeliveries": true, "maxInFlightLeases": true},
	"worker@1":          {"replicas": true, "concurrency": true, "processingDelayMs": true, "errorRate": true, "retryDelayMs": true, "backoffMultiplier": true, "jitterRatio": true, "maxAttempts": true, "idempotent": true, "scaleDownDrain": true},
	"database@1":        {"poolSize": true, "rateQuotaPerSec": true, "queueCapacity": true, "overloadPolicy": true, "readLatencyMs": true, "writeLatencyMs": true, "timeoutMs": true, "readReplicas": true, "readReplicaLagMs": true, "readDuringPrimaryOutage": true},
	"cache@1":           {"capacity": true, "ttlMs": true, "evictionPolicy": true, "populateOnMiss": true, "lookupLatencyMs": true},
	"external@1":        {"baselineLatencyMs": true, "errorRate": true, "timeoutMs": true, "quotaPerSecond": true},
	"decision@1":        {"mode": true, "matchClass": true, "trueWeight": true, "delayMs": true},
	"sink@1":            {"outcome": true},
}

var allowedFaultKinds = map[string]bool{
	"outage":         true,
	"restore":        true,
	"set_latency":    true,
	"set_error_rate": true,
	"set_replicas":   true,
	"set_capacity":   true,
	"set_rate":       true,
}

type PlaygroundComponentDef struct {
	ID           string         `json:"id"`
	Label        string         `json:"label"`
	ProfileRef   string         `json:"profileRef"`
	ComponentRef string         `json:"componentRef,omitempty"`
	Params       map[string]any `json:"params,omitempty"`
}

type PlaygroundEdgeEndpoint struct {
	NodeID string `json:"nodeId"`
	Port   string `json:"port"`
}

type PlaygroundEdgeDef struct {
	ID       string                 `json:"id"`
	From     PlaygroundEdgeEndpoint `json:"from"`
	To       PlaygroundEdgeEndpoint `json:"to"`
	Label    string                 `json:"label,omitempty"`
	DelayMs  *int                   `json:"delayMs,omitempty"`
	Weight   *float64               `json:"weight,omitempty"`
	RouteKey string                 `json:"routeKey,omitempty"`
}

type PlaygroundFaultDef struct {
	ID           string   `json:"id"`
	AtMs         int      `json:"atMs"`
	TargetNodeID string   `json:"targetNodeId"`
	Kind         string   `json:"kind"`
	Value        *float64 `json:"value,omitempty"`
}

type PlaygroundScenarioGraph struct {
	Version int                      `json:"version"`
	ID      string                   `json:"id"`
	Title   string                   `json:"title"`
	Nodes   []PlaygroundComponentDef `json:"nodes"`
	Edges   []PlaygroundEdgeDef      `json:"edges"`
	Faults  []PlaygroundFaultDef     `json:"faults,omitempty"`
}

type ProposePlaygroundResult struct {
	Scenario    PlaygroundScenarioGraph `json:"scenario"`
	Assumptions []string                `json:"assumptions,omitempty"`
}

type PlaygroundNodeBindingProposal struct {
	Alias      string   `json:"alias"`
	Status     string   `json:"status"` // playable | needs_input | decorative
	ProfileRef string   `json:"profileRef,omitempty"`
	Choices    []string `json:"choices,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

type PlaygroundEdgeBindingProposal struct {
	Alias    string `json:"alias"`
	Status   string `json:"status"` // playable | needs_input | decorative
	FromPort string `json:"fromPort,omitempty"`
	ToPort   string `json:"toPort,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type MapPlaygroundSelectionResult struct {
	Nodes       []PlaygroundNodeBindingProposal `json:"nodes"`
	Edges       []PlaygroundEdgeBindingProposal `json:"edges"`
	Assumptions []string                        `json:"assumptions,omitempty"`
}

type PlaygroundPatchOp struct {
	Op            string         `json:"op"` // assign_profile | set_param | bind_port | schedule_fault | add_node | remove_node | add_edge | remove_edge | set_edge_param | set_window | set_seed | set_title
	TargetNodeID  string         `json:"targetNodeId,omitempty"`
	TargetEdgeID  string         `json:"targetEdgeId,omitempty"`
	Label         string         `json:"label,omitempty"`
	ProfileRef    string         `json:"profileRef,omitempty"`
	ComponentRef  string         `json:"componentRef,omitempty"`
	Params        map[string]any `json:"params,omitempty"`
	ParamKey      string         `json:"paramKey,omitempty"`
	ParamValue    any            `json:"paramValue,omitempty"`
	FromNodeID    string         `json:"fromNodeId,omitempty"`
	FromPort      string         `json:"fromPort,omitempty"`
	ToNodeID      string         `json:"toNodeId,omitempty"`
	ToPort        string         `json:"toPort,omitempty"`
	DelayMs       *int           `json:"delayMs,omitempty"`
	Weight        *float64       `json:"weight,omitempty"`
	FaultKind     string         `json:"faultKind,omitempty"`
	FaultAtMs     *int           `json:"faultAtMs,omitempty"`
	FaultValue    *float64       `json:"faultValue,omitempty"`
	WarmupMs      *int           `json:"warmupMs,omitempty"`
	MeasurementMs *int           `json:"measurementMs,omitempty"`
	DrainMs       *int           `json:"drainMs,omitempty"`
	Seed          *int           `json:"seed,omitempty"`
}

type ProposePlaygroundPatchResult struct {
	BaseRevision int                 `json:"baseRevision"`
	Operations   []PlaygroundPatchOp `json:"operations"`
	Reason       string              `json:"reason,omitempty"`
}

type ProposePlaygroundArgs struct {
	Title       string                   `json:"title"`
	Answer      string                   `json:"answer"`
	ID          string                   `json:"id"`
	Nodes       []PlaygroundComponentDef `json:"nodes"`
	Edges       []PlaygroundEdgeDef      `json:"edges"`
	Faults      []PlaygroundFaultDef     `json:"faults"`
	Assumptions []string                 `json:"assumptions"`
}

type MapPlaygroundSelectionArgs struct {
	Answer      string                          `json:"answer"`
	Nodes       []PlaygroundNodeBindingProposal `json:"nodes"`
	Edges       []PlaygroundEdgeBindingProposal `json:"edges"`
	Assumptions []string                        `json:"assumptions"`
}

type ProposePlaygroundPatchArgs struct {
	Answer       string              `json:"answer"`
	BaseRevision int                 `json:"baseRevision"`
	Operations   []PlaygroundPatchOp `json:"operations"`
	Reason       string              `json:"reason"`
}

func normalizePlaygroundProse(raw string) string {
	replacer := strings.NewReplacer(
		"<->", "↔",
		"-->", "→",
		"->", "→",
		"=>", "⇒",
		"\r", " ",
		"\n", " ",
		"\t", " ",
	)
	return strings.TrimSpace(replacer.Replace(raw))
}

func validateSafePlaygroundText(raw string, maxRunes int, field string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" ||
		utf8.RuneCountInString(trimmed) > maxRunes ||
		strings.ContainsAny(trimmed, "<>\r\n\t") ||
		hasUnsafeText(trimmed) ||
		externalURLPattern.MatchString(trimmed) {
		return "", ErrProviderInvalidOutput(fmt.Sprintf("Playground %s is invalid or unsafe.", field))
	}
	return trimmed, nil
}

func clampPlaygroundParamNumber(key string, val float64) float64 {
	if val < 0 {
		val = 0
	}
	if key == "ttlMs" && val < 100 {
		val = 100
	}
	if val > maxPlaygroundParamNumber {
		return maxPlaygroundParamNumber
	}
	return val
}

func validateParamMap(profileRef string, raw map[string]any) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	allowed := allowedPlaygroundParamKeys[profileRef]
	clean := make(map[string]any, len(raw))
	for k, v := range raw {
		if !allowed[k] {
			return nil, ErrProviderInvalidOutput(fmt.Sprintf("Parameter %q is not allowed for %s.", k, profileRef))
		}
		switch val := v.(type) {
		case float64:
			if math.IsNaN(val) || math.IsInf(val, 0) {
				return nil, ErrProviderInvalidOutput(fmt.Sprintf("Parameter %q value is out of range.", k))
			}
			clean[k] = clampPlaygroundParamNumber(k, val)
		case bool:
			clean[k] = val
		case string:
			s, err := validateSafePlaygroundText(val, 40, "param")
			if err != nil {
				return nil, err
			}
			clean[k] = s
		default:
			return nil, ErrProviderInvalidOutput(fmt.Sprintf("Parameter %q must be a scalar value.", k))
		}
	}
	return clean, nil
}

func ValidatePlaygroundScenarioGraph(raw PlaygroundScenarioGraph) (PlaygroundScenarioGraph, error) {
	if raw.Version != PlaygroundScenarioVersion {
		return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground scenario version must be 2.")
	}
	id, err := validateSafePlaygroundText(raw.ID, MaxPlaygroundIDLen, "id")
	if err != nil {
		return PlaygroundScenarioGraph{}, err
	}
	title, err := validateSafePlaygroundText(raw.Title, MaxPlaygroundLabelLen, "title")
	if err != nil {
		return PlaygroundScenarioGraph{}, err
	}
	if len(raw.Nodes) == 0 || len(raw.Nodes) > MaxPlaygroundNodes {
		return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground scenario node count is out of range.")
	}
	if len(raw.Edges) > MaxPlaygroundEdges {
		return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground scenario edge count is out of range.")
	}
	if len(raw.Faults) > MaxPlaygroundFaults {
		return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground fault count is out of range.")
	}

	nodeProfiles := make(map[string]string, len(raw.Nodes))
	cleanNodes := make([]PlaygroundComponentDef, 0, len(raw.Nodes))
	for _, n := range raw.Nodes {
		nid, err := validateSafePlaygroundText(n.ID, MaxPlaygroundIDLen, "node id")
		if err != nil {
			return PlaygroundScenarioGraph{}, err
		}
		if _, dup := nodeProfiles[nid]; dup {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Duplicate node id in playground scenario.")
		}
		label, err := validateSafePlaygroundText(n.Label, MaxPlaygroundLabelLen, "node label")
		if err != nil {
			return PlaygroundScenarioGraph{}, err
		}
		profileRef := strings.TrimSpace(n.ProfileRef)
		if _, ok := allowedPlaygroundProfiles[profileRef]; !ok {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Unsupported profileRef in playground scenario.")
		}
		compRef := ""
		if strings.TrimSpace(n.ComponentRef) != "" {
			compRef = normalizeNibComponentID(strings.Split(strings.TrimSpace(n.ComponentRef), "@")[0])
		}
		params, err := validateParamMap(profileRef, n.Params)
		if err != nil {
			return PlaygroundScenarioGraph{}, err
		}
		nodeProfiles[nid] = profileRef
		cleanNodes = append(cleanNodes, PlaygroundComponentDef{
			ID:           nid,
			Label:        label,
			ProfileRef:   profileRef,
			ComponentRef: compRef,
			Params:       params,
		})
	}

	seenEdges := make(map[string]bool, len(raw.Edges))
	cleanEdges := make([]PlaygroundEdgeDef, 0, len(raw.Edges))
	for _, e := range raw.Edges {
		eid, err := validateSafePlaygroundText(e.ID, MaxPlaygroundIDLen, "edge id")
		if err != nil {
			return PlaygroundScenarioGraph{}, err
		}
		if seenEdges[eid] {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Duplicate edge id in playground scenario.")
		}
		seenEdges[eid] = true
		fromProf, okFrom := nodeProfiles[e.From.NodeID]
		toProf, okTo := nodeProfiles[e.To.NodeID]
		if !okFrom || !okTo {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground edge references an unknown node.")
		}
		if !allowedPlaygroundProfiles[fromProf].Out[e.From.Port] || !allowedPlaygroundProfiles[toProf].In[e.To.Port] {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground edge references an invalid port.")
		}
		if e.DelayMs != nil && (*e.DelayMs < 0 || *e.DelayMs > 60_000) {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground edge delayMs is out of range.")
		}
		if e.Weight != nil && (math.IsNaN(*e.Weight) || math.IsInf(*e.Weight, 0) || *e.Weight <= 0 || *e.Weight > 1000) {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground edge weight is out of range.")
		}
		label := ""
		if strings.TrimSpace(e.Label) != "" {
			label, err = validateSafePlaygroundText(e.Label, MaxNibEdgeLabelRunes, "edge label")
			if err != nil {
				return PlaygroundScenarioGraph{}, err
			}
		}
		cleanEdges = append(cleanEdges, PlaygroundEdgeDef{
			ID:       eid,
			From:     e.From,
			To:       e.To,
			Label:    label,
			DelayMs:  e.DelayMs,
			Weight:   e.Weight,
			RouteKey: strings.TrimSpace(e.RouteKey),
		})
	}

	cleanFaults := make([]PlaygroundFaultDef, 0, len(raw.Faults))
	for _, f := range raw.Faults {
		fid, err := validateSafePlaygroundText(f.ID, MaxPlaygroundIDLen, "fault id")
		if err != nil {
			return PlaygroundScenarioGraph{}, err
		}
		if _, ok := nodeProfiles[f.TargetNodeID]; !ok {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground fault references an unknown node.")
		}
		if !allowedFaultKinds[f.Kind] || f.AtMs < 0 || f.AtMs > 3_600_000 {
			return PlaygroundScenarioGraph{}, ErrProviderInvalidOutput("Playground fault is invalid or out of range.")
		}
		cleanFaults = append(cleanFaults, PlaygroundFaultDef{
			ID:           fid,
			AtMs:         f.AtMs,
			TargetNodeID: f.TargetNodeID,
			Kind:         f.Kind,
			Value:        f.Value,
		})
	}

	return PlaygroundScenarioGraph{
		Version: PlaygroundScenarioVersion,
		ID:      id,
		Title:   title,
		Nodes:   cleanNodes,
		Edges:   cleanEdges,
		Faults:  cleanFaults,
	}, nil
}

func validateAssumptions(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if len(out) >= MaxPlaygroundAssumpt {
			break
		}
		clean, err := validateSafePlaygroundText(item, MaxPlaygroundAssumptLn, "assumption")
		if err == nil {
			out = append(out, clean)
		}
	}
	return out
}

func validatePlaygroundMapping(req GenerateRequest, args MapPlaygroundSelectionArgs) (*MapPlaygroundSelectionResult, error) {
	knownNodes := make(map[string]bool, len(req.Nodes))
	for _, n := range req.Nodes {
		knownNodes[n.ID] = true
	}
	knownEdges := make(map[string]bool, len(req.Edges))
	for _, e := range req.Edges {
		if e.ID != "" {
			knownEdges[e.ID] = true
		}
	}
	if len(args.Nodes) > MaxPlaygroundNodes || len(args.Edges) > MaxPlaygroundEdges {
		return nil, ErrProviderInvalidOutput("Playground mapping exceeded maximum size.")
	}
	cleanNodes := make([]PlaygroundNodeBindingProposal, 0, len(args.Nodes))
	for _, n := range args.Nodes {
		if !knownNodes[n.Alias] {
			return nil, ErrProviderInvalidOutput("Playground mapping referenced an unknown node alias.")
		}
		if n.Status != "playable" && n.Status != "needs_input" && n.Status != "decorative" {
			return nil, ErrProviderInvalidOutput("Playground mapping status is invalid.")
		}
		if n.ProfileRef != "" {
			if _, ok := allowedPlaygroundProfiles[n.ProfileRef]; !ok {
				return nil, ErrProviderInvalidOutput("Playground mapping proposed an unsupported profileRef.")
			}
		}
		cleanNodes = append(cleanNodes, n)
	}
	cleanEdges := make([]PlaygroundEdgeBindingProposal, 0, len(args.Edges))
	for _, e := range args.Edges {
		if !knownEdges[e.Alias] {
			return nil, ErrProviderInvalidOutput("Playground mapping referenced an unknown edge alias.")
		}
		if e.Status != "playable" && e.Status != "needs_input" && e.Status != "decorative" {
			return nil, ErrProviderInvalidOutput("Playground mapping edge status is invalid.")
		}
		cleanEdges = append(cleanEdges, e)
	}
	return &MapPlaygroundSelectionResult{
		Nodes:       cleanNodes,
		Edges:       cleanEdges,
		Assumptions: validateAssumptions(args.Assumptions),
	}, nil
}

func validatePlaygroundPatch(args ProposePlaygroundPatchArgs) (*ProposePlaygroundPatchResult, error) {
	if args.BaseRevision < 0 {
		return nil, ErrProviderInvalidOutput("Playground patch baseRevision must be nonnegative.")
	}
	if len(args.Operations) == 0 || len(args.Operations) > MaxPlaygroundOps {
		return nil, ErrProviderInvalidOutput(fmt.Sprintf("Playground patch must include between 1 and %d operations.", MaxPlaygroundOps))
	}
	for i := range args.Operations {
		op := &args.Operations[i]
		switch op.Op {
		case "assign_profile":
			if op.TargetNodeID == "" {
				return nil, ErrProviderInvalidOutput("assign_profile requires targetNodeId.")
			}
			if _, ok := allowedPlaygroundProfiles[op.ProfileRef]; !ok {
				return nil, ErrProviderInvalidOutput("assign_profile proposed an unsupported profileRef.")
			}
		case "set_param":
			if op.TargetNodeID == "" || op.ParamKey == "" {
				return nil, ErrProviderInvalidOutput("set_param requires targetNodeId and paramKey.")
			}
			if op.ProfileRef != "" {
				clean, err := validateParamMap(op.ProfileRef, map[string]any{op.ParamKey: op.ParamValue})
				if err != nil {
					return nil, err
				}
				op.ParamValue = clean[op.ParamKey]
			} else if val, ok := op.ParamValue.(float64); ok {
				if math.IsNaN(val) || math.IsInf(val, 0) {
					return nil, ErrProviderInvalidOutput(fmt.Sprintf("Parameter %q value is out of range.", op.ParamKey))
				}
				op.ParamValue = clampPlaygroundParamNumber(op.ParamKey, val)
			}
		case "bind_port":
			if op.TargetEdgeID == "" || (op.FromPort == "" && op.ToPort == "") {
				return nil, ErrProviderInvalidOutput("bind_port requires targetEdgeId and a port.")
			}
		case "schedule_fault":
			if op.TargetNodeID == "" || !allowedFaultKinds[op.FaultKind] || op.FaultAtMs == nil || *op.FaultAtMs < 0 || *op.FaultAtMs > 3_600_000 {
				return nil, ErrProviderInvalidOutput("schedule_fault has invalid fields.")
			}
		case "add_node":
			if _, err := validateSafePlaygroundText(op.TargetNodeID, MaxPlaygroundIDLen, "add_node targetNodeId"); err != nil {
				return nil, err
			}
			if _, err := validateSafePlaygroundText(op.Label, MaxPlaygroundLabelLen, "add_node label"); err != nil {
				return nil, err
			}
			if _, ok := allowedPlaygroundProfiles[op.ProfileRef]; !ok {
				return nil, ErrProviderInvalidOutput("add_node proposed an unsupported profileRef.")
			}
			if strings.TrimSpace(op.ComponentRef) != "" {
				if _, err := validateSafePlaygroundText(op.ComponentRef, MaxPlaygroundIDLen, "add_node componentRef"); err != nil {
					return nil, err
				}
			}
			cleanParams, err := validateParamMap(op.ProfileRef, op.Params)
			if err != nil {
				return nil, err
			}
			op.Params = cleanParams
		case "remove_node":
			if _, err := validateSafePlaygroundText(op.TargetNodeID, MaxPlaygroundIDLen, "remove_node targetNodeId"); err != nil {
				return nil, err
			}
		case "add_edge":
			if _, err := validateSafePlaygroundText(op.TargetEdgeID, MaxPlaygroundIDLen, "add_edge targetEdgeId"); err != nil {
				return nil, err
			}
			if _, err := validateSafePlaygroundText(op.FromNodeID, MaxPlaygroundIDLen, "add_edge fromNodeId"); err != nil {
				return nil, err
			}
			if _, err := validateSafePlaygroundText(op.ToNodeID, MaxPlaygroundIDLen, "add_edge toNodeId"); err != nil {
				return nil, err
			}
			if _, err := validateSafePlaygroundText(op.FromPort, 40, "add_edge fromPort"); err != nil {
				return nil, err
			}
			if _, err := validateSafePlaygroundText(op.ToPort, 40, "add_edge toPort"); err != nil {
				return nil, err
			}
			if strings.TrimSpace(op.Label) != "" {
				if _, err := validateSafePlaygroundText(op.Label, MaxNibEdgeLabelRunes, "add_edge label"); err != nil {
					return nil, err
				}
			}
			if op.DelayMs != nil && (*op.DelayMs < 0 || *op.DelayMs > 60_000) {
				return nil, ErrProviderInvalidOutput("add_edge delayMs is out of range.")
			}
			if op.Weight != nil && (math.IsNaN(*op.Weight) || math.IsInf(*op.Weight, 0) || *op.Weight <= 0 || *op.Weight > 1000) {
				return nil, ErrProviderInvalidOutput("add_edge weight is out of range.")
			}
		case "remove_edge":
			if _, err := validateSafePlaygroundText(op.TargetEdgeID, MaxPlaygroundIDLen, "remove_edge targetEdgeId"); err != nil {
				return nil, err
			}
		case "set_edge_param":
			if _, err := validateSafePlaygroundText(op.TargetEdgeID, MaxPlaygroundIDLen, "set_edge_param targetEdgeId"); err != nil {
				return nil, err
			}
			if op.Label == "" && op.DelayMs == nil && op.Weight == nil {
				return nil, ErrProviderInvalidOutput("set_edge_param requires label, delayMs, or weight.")
			}
			if strings.TrimSpace(op.Label) != "" {
				if _, err := validateSafePlaygroundText(op.Label, MaxNibEdgeLabelRunes, "set_edge_param label"); err != nil {
					return nil, err
				}
			}
			if op.DelayMs != nil && (*op.DelayMs < 0 || *op.DelayMs > 60_000) {
				return nil, ErrProviderInvalidOutput("set_edge_param delayMs is out of range.")
			}
			if op.Weight != nil && (math.IsNaN(*op.Weight) || math.IsInf(*op.Weight, 0) || *op.Weight <= 0 || *op.Weight > 1000) {
				return nil, ErrProviderInvalidOutput("set_edge_param weight is out of range.")
			}
		case "set_window":
			if op.WarmupMs == nil && op.MeasurementMs == nil && op.DrainMs == nil {
				return nil, ErrProviderInvalidOutput("set_window requires at least one duration.")
			}
			if op.WarmupMs != nil && (*op.WarmupMs < 0 || *op.WarmupMs > 120_000) {
				return nil, ErrProviderInvalidOutput("set_window warmupMs is out of range.")
			}
			if op.MeasurementMs != nil && (*op.MeasurementMs < 500 || *op.MeasurementMs > 120_000) {
				return nil, ErrProviderInvalidOutput("set_window measurementMs is out of range.")
			}
			if op.DrainMs != nil && (*op.DrainMs < 0 || *op.DrainMs > 120_000) {
				return nil, ErrProviderInvalidOutput("set_window drainMs is out of range.")
			}
		case "set_seed":
			if op.Seed == nil || *op.Seed < 0 || *op.Seed > 1_000_000_000 {
				return nil, ErrProviderInvalidOutput("set_seed value is out of range.")
			}
		case "set_title":
			if _, err := validateSafePlaygroundText(op.Label, MaxPlaygroundLabelLen, "set_title label"); err != nil {
				return nil, err
			}
		default:
			return nil, ErrProviderInvalidOutput("Unsupported playground patch operation.")
		}
	}
	reason := ""
	if strings.TrimSpace(args.Reason) != "" {
		var err error
		reason, err = validateSafePlaygroundText(normalizePlaygroundProse(args.Reason), 300, "patch reason")
		if err != nil {
			return nil, err
		}
	}
	return &ProposePlaygroundPatchResult{
		BaseRevision: args.BaseRevision,
		Operations:   args.Operations,
		Reason:       reason,
	}, nil
}
