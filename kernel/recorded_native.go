//go:build !tinygo || modular || band

package kernel

// RecordedArticulations is gated separately from legato and staccato.
// The modular and band players decode the extended notes and pack maps.
const RecordedArticulations = true
