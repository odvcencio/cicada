//go:build !tinygo

package engine

// maxAutomationControls is how many prepared controls native render and
// playback accept. The portable kernel image stores a 16-bit count, so the
// browser build keeps 65535 (automation_limit_disabled.go).
const maxAutomationControls = 1 << 21

const automationLimitMessage = "automation exceeds 2097152 control points"
