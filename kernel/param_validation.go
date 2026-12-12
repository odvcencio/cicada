package kernel

import "math"

// ParamValidationCode is the outcome of ValidateParamValue. It is a plain
// code, not an error string, so checking a value on the render path allocates
// nothing and stays identical in every build.
type ParamValidationCode uint8

const (
	ParamValid ParamValidationCode = iota
	ParamUnknown
	ParamNotLive
	ParamNotFinite
	ParamOutOfRange
	ParamNotToggle
	ParamNotWhole
)

func (code ParamValidationCode) Error() string {
	switch code {
	case ParamUnknown:
		return "unknown parameter ID"
	case ParamNotLive:
		return "parameter is not live"
	case ParamNotFinite:
		return "parameter must be finite"
	case ParamOutOfRange:
		return "parameter is out of range"
	case ParamNotToggle:
		return "toggle parameter must be zero or one"
	case ParamNotWhole:
		return "parameter must be a whole number"
	}
	return ""
}

// ParamValueOff reports whether value is the explicit negative-infinity
// sentinel that carries a switchable (Off) parameter's source value off.
func ParamValueOff(spec ParamSpec, value float32) bool {
	return spec.Off && math.Float32bits(value) == 0xff800000
}

// ValidateParamValue is the one numeric gate for live parameter values:
// registry bounds, whole numbers where the registry requires them, toggles
// at exactly zero or one, and finite values except the negative-infinity
// sentinel on parameters declared switchable. Command decoding, queue
// admission, preview validation and engine application all use it, so a
// value cannot be accepted at one boundary and fault at another.
func ValidateParamValue(id ParamID, value float32) ParamValidationCode {
	spec, ok := Param(id)
	if !ok {
		return ParamUnknown
	}
	if !spec.Live {
		return ParamNotLive
	}
	if ParamValueOff(spec, value) {
		return ParamValid
	}
	if bits := math.Float32bits(value); bits&0x7f800000 == 0x7f800000 {
		return ParamNotFinite // NaN or an infinity the registry did not permit
	}
	if value < spec.Min || value > spec.Max {
		return ParamOutOfRange
	}
	if spec.Curve == "toggle" && value != 0 && value != 1 {
		return ParamNotToggle
	}
	if IsInteger(id) && value != float32(int32(value)) {
		return ParamNotWhole
	}
	return ParamValid
}
