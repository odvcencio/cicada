package main

import "encoding/json"

// workspaceFormIdentityFields are the hidden fields that distinguish one
// semantic form from another with the same visual container. The order is
// part of the identity string: the HTML snapshots and live DOM must use
// the same key, including for take and timeline forms.
var workspaceFormIdentityFields = [19]string{
	"action", "name", "pattern", "lane", "step", "track", "scene", "slot",
	"newName", "path", "index", "placement", "mode", "loop", "entry", "pad", "takeId", "timeline", "file",
}

// formatFormIdentity builds base + "/form:" + action followed by
// "/<field>:<value>" for each identity field present in hidden, in
// workspaceFormIdentityFields order. A field present with an empty value is
// still emitted ("/field:"), matching the former DOM scan, which emitted a
// field whenever its hidden input existed.
func formatFormIdentity(base, action string, hidden map[string]string) string {
	key := base + "/form:" + action
	for _, name := range workspaceFormIdentityFields {
		if value, ok := hidden[name]; ok {
			key += "/" + name + ":" + value
		}
	}
	return key
}

// shellServerTiming mirrors the server's per-request timing on a shell
// response. Every field is optional: older servers omit it entirely.
type shellServerTiming struct {
	LoadMS   float64 `json:"load_ms"`
	RenderMS float64 `json:"render_ms"`
	TotalMS  float64 `json:"total_ms"`
	// PayloadBytes is the server's count of the bytes it rendered, when it
	// reports one; the client also sums the region HTML it received.
	PayloadBytes int `json:"payload_bytes"`
}

// UnmarshalJSON accepts both the snake_case tags above and the camelCase
// spellings a server may use (loadMs, renderMs, totalMs, payloadBytes), so a
// client built against either naming still reads real server timings.
func (t *shellServerTiming) UnmarshalJSON(data []byte) error {
	type alias shellServerTiming
	plain := alias{}
	if err := json.Unmarshal(data, &plain); err != nil {
		return err
	}
	*t = shellServerTiming(plain)
	var camel struct {
		LoadMS       *float64 `json:"loadMs"`
		RenderMS     *float64 `json:"renderMs"`
		TotalMS      *float64 `json:"totalMs"`
		PayloadBytes *int     `json:"payloadBytes"`
	}
	if err := json.Unmarshal(data, &camel); err != nil {
		return err
	}
	if camel.LoadMS != nil {
		t.LoadMS = *camel.LoadMS
	}
	if camel.RenderMS != nil {
		t.RenderMS = *camel.RenderMS
	}
	if camel.TotalMS != nil {
		t.TotalMS = *camel.TotalMS
	}
	if camel.PayloadBytes != nil {
		t.PayloadBytes = *camel.PayloadBytes
	}
	return nil
}

// shellRegionTiming is the client telemetry stamped on #studio-shell as
// data-workspace-timing after a shell region apply. The phase fields are
// milliseconds measured by the phase callback applyTree reports; regions,
// unchanged and payload_bytes describe the response that was applied.
type shellRegionTiming struct {
	TotalMS      float64 `json:"total_ms"`
	ParseMS      float64 `json:"parse_ms"`
	StateMS      float64 `json:"state_ms"`
	DiffMS       float64 `json:"diff_ms"`
	PatchMS      float64 `json:"patch_ms"`
	Regions      int     `json:"regions"`
	Unchanged    int     `json:"unchanged"`
	PayloadBytes int     `json:"payload_bytes"`

	ServerLoadMS   float64 `json:"server_load_ms,omitempty"`
	ServerRenderMS float64 `json:"server_render_ms,omitempty"`
	ServerTotalMS  float64 `json:"server_total_ms,omitempty"`
}

// encode renders the timing as the JSON value stored in the
// data-workspace-timing attribute.
func (t shellRegionTiming) encode() string {
	encoded, err := json.Marshal(t)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
