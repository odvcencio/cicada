//go:build tinygo

package engine

// maxAutomationControls is the portable kernel's limit: the kernel image
// stores the control count in 16 bits.
const maxAutomationControls = 65535

const automationLimitMessage = "automation exceeds 65535 control points"
