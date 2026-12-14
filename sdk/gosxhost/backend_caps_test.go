package gosxhost_test

import (
	"testing"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/sdk/gosxhost"
)

// TestSupportedCapabilitiesCoverTheKernel keeps the capability bits the GoSX
// processor accepts in step with the bits the kernel advertises: the processor
// refuses a kernel that advertises a bit its backend does not list.
func TestSupportedCapabilitiesCoverTheKernel(t *testing.T) {
	advertised := kernelimage.CapabilityChords | kernelimage.CapabilityUnifiedImage | kernelimage.CapabilitySpatial |
		kernelimage.CapabilityPerformance | kernelimage.CapabilityGestures | kernelimage.CapabilityLiveIdentity |
		kernelimage.CapabilityLiveGroups | kernelimage.CapabilityMeters | kernelimage.CapabilitySharedControls |
		kernelimage.CapabilityBand |
		uint32(kernelimage.SupportedCapabilities) | uint32(kernelimage.KeysCapability)
	if missing := advertised &^ gosxhost.SupportedCapabilities; missing != 0 {
		t.Fatalf("kernel advertises capability bits %#x that gosxhost.SupportedCapabilities does not list", missing)
	}
}
