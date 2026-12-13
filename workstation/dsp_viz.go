package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/kernel/fx/pro"
	"m31labs.dev/cicada/project"
	"m31labs.dev/gosx"
)

// deviceEffectVisual renders an inline dark-studio SVG curve above EQ,
// compressor, and limiter insert parameters in Device Dock.
func (s *studioApp) deviceEffectVisual(v workspace, effect mixerReturn) gosx.Node {
	switch effect.Kind {
	case "eq":
		return eqCurveSVG(v.Project, effect)
	case "comp":
		return compCurveSVG(v.Project, effect)
	case "limiter":
		return limiterCurveSVG(v.Project, effect)
	default:
		return gosx.Fragment()
	}
}

func projectEffect(p *project.Project, name string) *project.Effect {
	if p == nil {
		return nil
	}
	for i := range p.Effects {
		if p.Effects[i].ID == name {
			return &p.Effects[i]
		}
	}
	return nil
}

func eqBandsForVisual(p *project.Project, effect mixerReturn) [4]pro.Band {
	var bands [4]pro.Band
	bands[0] = pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1}
	applyBandField := func(idx int, field string, str string, num *float64) {
		if idx < 0 || idx >= 4 {
			return
		}
		if !bands[idx].Enabled {
			bands[idx] = pro.Band{Enabled: true, Type: pro.Peak, FrequencyHz: 1000, Q: 1}
		}
		switch field {
		case "type":
			switch strings.ToLower(strings.TrimSpace(str)) {
			case "peak":
				bands[idx].Type = pro.Peak
			case "low_shelf":
				bands[idx].Type = pro.LowShelf
			case "high_shelf":
				bands[idx].Type = pro.HighShelf
			case "highpass":
				bands[idx].Type = pro.Highpass
			case "lowpass":
				bands[idx].Type = pro.Lowpass
			}
		case "frequency":
			if num != nil && *num > 0 {
				bands[idx].FrequencyHz = *num
			}
		case "q":
			if num != nil && *num > 0 {
				bands[idx].Q = *num
			}
		case "gain":
			if num != nil {
				bands[idx].GainDB = *num
			}
		}
	}
	parseBandKey := func(key string) (int, string, bool) {
		switch key {
		case "type", "frequency", "q", "gain":
			return 0, key, true
		}
		for i, prefix := range []string{"band1_", "band2_", "band3_", "band4_"} {
			if base, ok := strings.CutPrefix(key, prefix); ok {
				switch base {
				case "type", "frequency", "q", "gain":
					return i, base, true
				}
			}
		}
		return 0, "", false
	}
	if model := projectEffect(p, effect.Name); model != nil {
		for k, val := range model.Params {
			if idx, base, ok := parseBandKey(k); ok {
				applyBandField(idx, base, val.Text, val.Number)
			}
		}
	}
	for _, f := range effect.Fields {
		key := strings.TrimPrefix(f.Path, effect.Name+".")
		idx, base, ok := parseBandKey(key)
		if !ok {
			continue
		}
		var num *float64
		if v, isNum := f.Value.(float64); isNum {
			num = &v
		}
		applyBandField(idx, base, fmt.Sprint(f.Value), num)
	}
	return bands
}

type biquadCoeffs struct {
	b0, b1, b2, a1, a2 float64
}

func designVisualBiquad(sampleRate float64, band pro.Band) (biquadCoeffs, bool) {
	if !band.Enabled || band.FrequencyHz < 10 || band.FrequencyHz > .45*sampleRate || band.Q < .1 || band.Q > 20 || band.GainDB < -24 || band.GainDB > 24 {
		return biquadCoeffs{}, false
	}
	if band.GainDB == 0 && band.Type <= pro.HighShelf {
		return biquadCoeffs{b0: 1}, true
	}
	w := 2 * math.Pi * band.FrequencyHz / sampleRate
	s, c := detmath.Sincos(w)
	a := detmath.Pow(10, band.GainDB/40)
	alpha := s / (2 * band.Q)
	var b0, b1, b2, a0, a1, a2 float64
	switch band.Type {
	case pro.Peak:
		b0, b1, b2 = 1+alpha*a, -2*c, 1-alpha*a
		a0, a1, a2 = 1+alpha/a, -2*c, 1-alpha/a
	case pro.LowShelf:
		beta := math.Sqrt(2*a) * s
		b0 = a * ((a + 1) - (a-1)*c + beta)
		b1 = 2 * a * ((a - 1) - (a+1)*c)
		b2 = a * ((a + 1) - (a-1)*c - beta)
		a0 = (a + 1) + (a-1)*c + beta
		a1 = -2 * ((a - 1) + (a+1)*c)
		a2 = (a + 1) + (a-1)*c - beta
	case pro.HighShelf:
		beta := math.Sqrt(2*a) * s
		b0 = a * ((a + 1) + (a-1)*c + beta)
		b1 = -2 * a * ((a - 1) + (a+1)*c)
		b2 = a * ((a + 1) + (a-1)*c - beta)
		a0 = (a + 1) - (a-1)*c + beta
		a1 = 2 * ((a - 1) - (a+1)*c)
		a2 = (a + 1) - (a-1)*c - beta
	case pro.Highpass:
		b0, b1, b2 = (1+c)/2, -(1 + c), (1+c)/2
		a0, a1, a2 = 1+alpha, -2*c, 1-alpha
	case pro.Lowpass:
		b0, b1, b2 = (1-c)/2, 1-c, (1-c)/2
		a0, a1, a2 = 1+alpha, -2*c, 1-alpha
	}
	return biquadCoeffs{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: a1 / a0, a2: a2 / a0}, true
}

func biquadMagSquared(q biquadCoeffs, w float64) float64 {
	c1, s1 := math.Cos(w), math.Sin(w)
	c2, s2 := math.Cos(2*w), math.Sin(2*w)
	numRe := q.b0 + q.b1*c1 + q.b2*c2
	numIm := -q.b1*s1 - q.b2*s2
	denRe := 1 + q.a1*c1 + q.a2*c2
	denIm := -q.a1*s1 - q.a2*s2
	den := denRe*denRe + denIm*denIm
	if den < 1e-24 {
		den = 1e-24
	}
	return (numRe*numRe + numIm*numIm) / den
}

func eqCascadeMagnitudeDB(bands [4]pro.Band, hz, sampleRate float64) float64 {
	var coeffs [4]biquadCoeffs
	var active [4]bool
	for i, band := range bands {
		coeffs[i], active[i] = designVisualBiquad(sampleRate, band)
	}
	return eqCascadeCoeffsMagnitudeDB(coeffs, active, hz, sampleRate)
}

func eqCascadeCoeffsMagnitudeDB(coeffs [4]biquadCoeffs, active [4]bool, hz, sampleRate float64) float64 {
	w := 2 * math.Pi * hz / sampleRate
	mag2 := 1.0
	for b := range coeffs {
		if active[b] {
			mag2 *= biquadMagSquared(coeffs[b], w)
		}
	}
	if mag2 < 1e-12 {
		mag2 = 1e-12
	}
	return 10 * math.Log10(mag2)
}

func eqTypeName(t pro.EQType) string {
	switch t {
	case pro.LowShelf:
		return "low_shelf"
	case pro.HighShelf:
		return "high_shelf"
	case pro.Highpass:
		return "highpass"
	case pro.Lowpass:
		return "lowpass"
	default:
		return "peak"
	}
}

func eqCurveSVG(p *project.Project, effect mixerReturn) gosx.Node {
	const (
		width      = 320.0
		height     = 124.0
		padL       = 30.0
		padR       = 10.0
		padT       = 10.0
		padB       = 18.0
		plotW      = width - padL - padR
		plotH      = height - padT - padB
		sampleRate = 48000.0
		minHz      = 20.0
		maxHz      = 20000.0
		minDB      = -24.0
		maxDB      = 24.0
	)
	bands := eqBandsForVisual(p, effect)
	var coeffs [4]biquadCoeffs
	var active [4]bool
	for i, band := range bands {
		coeffs[i], active[i] = designVisualBiquad(sampleRate, band)
	}
	logSpan := math.Log10(maxHz / minHz)
	freqX := func(hz float64) float64 {
		clamped := math.Max(minHz, math.Min(maxHz, hz))
		return padL + plotW*math.Log10(clamped/minHz)/logSpan
	}
	dbY := func(db float64) float64 {
		clamped := math.Max(minDB, math.Min(maxDB, db))
		return padT + plotH*(maxDB-clamped)/(maxDB-minDB)
	}
	zeroY := dbY(0)

	const points = 96
	var line, area strings.Builder
	for i := 0; i <= points; i++ {
		frac := float64(i) / points
		hz := minHz * math.Pow(maxHz/minHz, frac)
		db := eqCascadeCoeffsMagnitudeDB(coeffs, active, hz, sampleRate)
		x, y := freqX(hz), dbY(db)
		if i == 0 {
			fmt.Fprintf(&line, "M %.2f %.2f", x, y)
			fmt.Fprintf(&area, "M %.2f %.2f L %.2f %.2f", x, zeroY, x, y)
		} else {
			fmt.Fprintf(&line, " L %.2f %.2f", x, y)
			fmt.Fprintf(&area, " L %.2f %.2f", x, y)
		}
	}
	fmt.Fprintf(&area, " L %.2f %.2f Z", freqX(maxHz), zeroY)

	var grid []gosx.Node
	grid = append(grid, gosx.El("rect", gosx.Attrs(
		gosx.Attr("class", "dsp-plot-bg"),
		gosx.Attr("x", fmt.Sprintf("%.1f", padL)), gosx.Attr("y", fmt.Sprintf("%.1f", padT)),
		gosx.Attr("width", fmt.Sprintf("%.1f", plotW)), gosx.Attr("height", fmt.Sprintf("%.1f", plotH)),
	)))
	for _, db := range []float64{24, 12, 0, -12, -24} {
		y := dbY(db)
		cls := "dsp-grid"
		if db == 0 {
			cls = "dsp-grid dsp-grid-zero"
		}
		grid = append(grid, gosx.El("line", gosx.Attrs(
			gosx.Attr("class", cls),
			gosx.Attr("x1", fmt.Sprintf("%.1f", padL)), gosx.Attr("y1", fmt.Sprintf("%.2f", y)),
			gosx.Attr("x2", fmt.Sprintf("%.1f", padL+plotW)), gosx.Attr("y2", fmt.Sprintf("%.2f", y)),
		)))
		label := fmt.Sprintf("%+.0f", db)
		if db == 0 {
			label = "0"
		}
		grid = append(grid, gosx.El("text", gosx.Attrs(
			gosx.Attr("class", "dsp-axis-label"),
			gosx.Attr("x", fmt.Sprintf("%.1f", padL-4)), gosx.Attr("y", fmt.Sprintf("%.2f", y+3)),
			gosx.Attr("text-anchor", "end"),
		), gosx.Text(label)))
	}
	freqLabels := map[float64]string{20: "20", 100: "100", 1000: "1k", 10000: "10k", 20000: "20k"}
	for _, hz := range []float64{20, 50, 100, 200, 500, 1000, 2000, 5000, 10000, 20000} {
		x := freqX(hz)
		grid = append(grid, gosx.El("line", gosx.Attrs(
			gosx.Attr("class", "dsp-grid"),
			gosx.Attr("x1", fmt.Sprintf("%.2f", x)), gosx.Attr("y1", fmt.Sprintf("%.1f", padT)),
			gosx.Attr("x2", fmt.Sprintf("%.2f", x)), gosx.Attr("y2", fmt.Sprintf("%.1f", padT+plotH)),
		)))
		if label, ok := freqLabels[hz]; ok {
			anchor := "middle"
			if hz == 20 {
				anchor = "start"
			} else if hz == 20000 {
				anchor = "end"
			}
			grid = append(grid, gosx.El("text", gosx.Attrs(
				gosx.Attr("class", "dsp-axis-label"),
				gosx.Attr("x", fmt.Sprintf("%.2f", x)), gosx.Attr("y", fmt.Sprintf("%.1f", height-4)),
				gosx.Attr("text-anchor", anchor),
			), gosx.Text(label)))
		}
	}

	var nodes []gosx.Node
	for i, band := range bands {
		if !active[i] {
			continue
		}
		nodeDB := band.GainDB
		if band.Type == pro.Highpass || band.Type == pro.Lowpass {
			mag2 := math.Max(1e-12, biquadMagSquared(coeffs[i], 2*math.Pi*band.FrequencyHz/sampleRate))
			nodeDB = 10 * math.Log10(mag2)
		}
		cx, cy := freqX(band.FrequencyHz), dbY(nodeDB)
		tip := fmt.Sprintf("Band %d · %s · %.0f Hz · Q %.2g · %+.1f dB", i+1, eqTypeName(band.Type), band.FrequencyHz, band.Q, band.GainDB)
		nodes = append(nodes, gosx.El("g", gosx.Attrs(gosx.Attr("class", "dsp-eq-node"), gosx.Attr("data-eq-band", strconv.Itoa(i+1))),
			gosx.El("title", gosx.Text(tip)),
			gosx.El("circle", gosx.Attrs(gosx.Attr("cx", fmt.Sprintf("%.2f", cx)), gosx.Attr("cy", fmt.Sprintf("%.2f", cy)), gosx.Attr("r", "6.5"))),
			gosx.El("text", gosx.Attrs(gosx.Attr("x", fmt.Sprintf("%.2f", cx)), gosx.Attr("y", fmt.Sprintf("%.2f", cy+3)), gosx.Attr("text-anchor", "middle")), gosx.Text(strconv.Itoa(i+1))),
		))
	}

	svg := gosx.El("svg", gosx.Attrs(
		gosx.Attr("class", "dsp-eq-curve"),
		gosx.Attr("viewBox", fmt.Sprintf("0 0 %.0f %.0f", width, height)),
		gosx.Attr("role", "img"),
		gosx.Attr("aria-label", effect.Name+" 4-band EQ magnitude response, 20 Hz to 20 kHz, -24 to +24 dB"),
	),
		gosx.Fragment(grid...),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "dsp-curve-fill"), gosx.Attr("d", area.String()))),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "dsp-curve-line"), gosx.Attr("d", line.String()))),
		gosx.Fragment(nodes...),
	)
	stage := gosx.El("div", gosx.Attrs(gosx.Attr("class", "dsp-eq-stage")),
		gosx.El("canvas", gosx.Attrs(
			gosx.Attr("class", "dsp-eq-spectrum"),
			gosx.Attr("data-eq-spectrum", ""),
			gosx.Attr("width", fmt.Sprintf("%.0f", width)),
			gosx.Attr("height", fmt.Sprintf("%.0f", height)),
			gosx.Attr("aria-hidden", "true"),
		)),
		svg,
	)
	return gosx.El("figure", gosx.Attrs(gosx.Attr("class", "dsp-viz"), gosx.Attr("data-dsp-viz", "eq")), stage)
}

func effectNumericParam(p *project.Project, effect mixerReturn, field string, fallback float64) float64 {
	if model := projectEffect(p, effect.Name); model != nil {
		if val, ok := model.Params[field]; ok && val.Number != nil {
			return *val.Number
		}
	}
	for _, f := range effect.Fields {
		if strings.TrimPrefix(f.Path, effect.Name+".") == field {
			if n, ok := f.Value.(float64); ok {
				return n
			}
		}
	}
	return fallback
}

func compReductionDB(inDB, threshold, ratio, knee float64) float64 {
	if ratio <= 1 {
		return 0
	}
	over := inDB - threshold
	slope := 1 - 1/ratio
	if knee <= 0 || over >= knee/2 {
		if over <= 0 {
			return 0
		}
		return over * slope
	}
	if over <= -knee/2 {
		return 0
	}
	x := over + knee/2
	return slope * x * x / (2 * knee)
}

func compCurveSVG(p *project.Project, effect mixerReturn) gosx.Node {
	defaults := fx.DefaultCompParams()
	threshold := math.Max(-48, math.Min(0, effectNumericParam(p, effect, "threshold", defaults.Threshold)))
	ratio := math.Max(1, math.Min(20, effectNumericParam(p, effect, "ratio", defaults.Ratio)))
	knee := math.Max(0, math.Min(12, effectNumericParam(p, effect, "knee", defaults.Knee)))

	const (
		width  = 200.0
		height = 156.0
		padL   = 34.0
		padT   = 10.0
		size   = 124.0
		minDB  = -48.0
		maxDB  = 0.0
	)
	xAt := func(db float64) float64 {
		c := math.Max(minDB, math.Min(maxDB, db))
		return padL + size*(c-minDB)/(maxDB-minDB)
	}
	yAt := func(db float64) float64 {
		c := math.Max(minDB, math.Min(maxDB, db))
		return padT + size*(maxDB-c)/(maxDB-minDB)
	}

	nodes := dynGridNodes(padL, padT, size, minDB, maxDB, xAt, yAt)
	// Threshold crosshair guide.
	tx, ty := xAt(threshold), yAt(threshold-compReductionDB(threshold, threshold, ratio, knee))
	nodes = append(nodes,
		gosx.El("line", gosx.Attrs(
			gosx.Attr("class", "dsp-dyn-guide"),
			gosx.Attr("x1", fmt.Sprintf("%.2f", tx)), gosx.Attr("y1", fmt.Sprintf("%.1f", padT)),
			gosx.Attr("x2", fmt.Sprintf("%.2f", tx)), gosx.Attr("y2", fmt.Sprintf("%.1f", padT+size)),
		)),
	)

	var line, area strings.Builder
	for db := -48.0; db <= 0.0; db += 1.0 {
		out := db - compReductionDB(db, threshold, ratio, knee)
		x, y := xAt(db), yAt(out)
		if db == -48.0 {
			fmt.Fprintf(&line, "M %.2f %.2f", x, y)
			fmt.Fprintf(&area, "M %.2f %.2f L %.2f %.2f", x, padT+size, x, y)
		} else {
			fmt.Fprintf(&line, " L %.2f %.2f", x, y)
			fmt.Fprintf(&area, " L %.2f %.2f", x, y)
		}
	}
	fmt.Fprintf(&area, " L %.2f %.2f Z", xAt(0), padT+size)

	tip := fmt.Sprintf("Threshold %.1f dB · Ratio %.2g:1 · Knee %.1f dB", threshold, ratio, knee)
	nodes = append(nodes,
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "dsp-curve-fill"), gosx.Attr("d", area.String()))),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "dsp-curve-line"), gosx.Attr("d", line.String()))),
		gosx.El("circle", gosx.Attrs(gosx.Attr("class", "dsp-dyn-node"), gosx.Attr("cx", fmt.Sprintf("%.2f", tx)), gosx.Attr("cy", fmt.Sprintf("%.2f", ty)), gosx.Attr("r", "4")), gosx.El("title", gosx.Text(tip))),
		gosx.El("text", gosx.Attrs(gosx.Attr("class", "dsp-dyn-meta"), gosx.Attr("x", fmt.Sprintf("%.1f", padL+4)), gosx.Attr("y", fmt.Sprintf("%.1f", padT+12))), gosx.Text(fmt.Sprintf("%.0fdB %.2g:1", threshold, ratio))),
	)
	svg := gosx.El("svg", gosx.Attrs(
		gosx.Attr("class", "dsp-dyn-curve"),
		gosx.Attr("viewBox", fmt.Sprintf("0 0 %.0f %.0f", width, height)),
		gosx.Attr("role", "img"),
		gosx.Attr("aria-label", effect.Name+" compressor transfer curve, -48 to 0 dB"),
	), gosx.Fragment(nodes...))
	return gosx.El("figure", gosx.Attrs(gosx.Attr("class", "dsp-viz"), gosx.Attr("data-dsp-viz", "comp")), svg)
}

func limiterCurveSVG(p *project.Project, effect mixerReturn) gosx.Node {
	defaults := pro.DefaultLimiterParams()
	ceiling := math.Max(-48, math.Min(0, effectNumericParam(p, effect, "ceiling", defaults.CeilingDBTP)))

	const (
		width  = 200.0
		height = 156.0
		padL   = 34.0
		padT   = 10.0
		size   = 124.0
		minDB  = -48.0
		maxDB  = 0.0
	)
	xAt := func(db float64) float64 {
		c := math.Max(minDB, math.Min(maxDB, db))
		return padL + size*(c-minDB)/(maxDB-minDB)
	}
	yAt := func(db float64) float64 {
		c := math.Max(minDB, math.Min(maxDB, db))
		return padT + size*(maxDB-c)/(maxDB-minDB)
	}

	nodes := dynGridNodes(padL, padT, size, minDB, maxDB, xAt, yAt)
	cx, cy := xAt(ceiling), yAt(ceiling)
	curvePath := fmt.Sprintf("M %.2f %.2f L %.2f %.2f L %.2f %.2f", xAt(-48), yAt(-48), cx, cy, xAt(0), cy)
	areaPath := fmt.Sprintf("M %.2f %.2f L %.2f %.2f L %.2f %.2f L %.2f %.2f L %.2f %.2f Z", xAt(-48), padT+size, xAt(-48), yAt(-48), cx, cy, xAt(0), cy, xAt(0), padT+size)

	nodes = append(nodes,
		gosx.El("line", gosx.Attrs(
			gosx.Attr("class", "dsp-dyn-ceiling"),
			gosx.Attr("x1", fmt.Sprintf("%.1f", padL)), gosx.Attr("y1", fmt.Sprintf("%.2f", cy)),
			gosx.Attr("x2", fmt.Sprintf("%.1f", padL+size)), gosx.Attr("y2", fmt.Sprintf("%.2f", cy)),
		)),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "dsp-curve-fill"), gosx.Attr("d", areaPath))),
		gosx.El("path", gosx.Attrs(gosx.Attr("class", "dsp-curve-line"), gosx.Attr("d", curvePath))),
		gosx.El("circle", gosx.Attrs(gosx.Attr("class", "dsp-dyn-node"), gosx.Attr("cx", fmt.Sprintf("%.2f", cx)), gosx.Attr("cy", fmt.Sprintf("%.2f", cy)), gosx.Attr("r", "4")),
			gosx.El("title", gosx.Text(fmt.Sprintf("Ceiling %.1f dBTP", ceiling)))),
		gosx.El("text", gosx.Attrs(gosx.Attr("class", "dsp-dyn-meta"), gosx.Attr("x", fmt.Sprintf("%.1f", padL+4)), gosx.Attr("y", fmt.Sprintf("%.1f", padT+12))),
			gosx.Text(fmt.Sprintf("ceil %.1f dBTP", ceiling))),
	)
	svg := gosx.El("svg", gosx.Attrs(
		gosx.Attr("class", "dsp-dyn-curve"),
		gosx.Attr("viewBox", fmt.Sprintf("0 0 %.0f %.0f", width, height)),
		gosx.Attr("role", "img"),
		gosx.Attr("aria-label", effect.Name+" limiter transfer curve, -48 to 0 dB"),
	), gosx.Fragment(nodes...))
	return gosx.El("figure", gosx.Attrs(gosx.Attr("class", "dsp-viz"), gosx.Attr("data-dsp-viz", "limiter")), svg)
}

func dynGridNodes(padL, padT, size, minDB, maxDB float64, xAt, yAt func(float64) float64) []gosx.Node {
	var nodes []gosx.Node
	nodes = append(nodes, gosx.El("rect", gosx.Attrs(
		gosx.Attr("class", "dsp-plot-bg"),
		gosx.Attr("x", fmt.Sprintf("%.1f", padL)), gosx.Attr("y", fmt.Sprintf("%.1f", padT)),
		gosx.Attr("width", fmt.Sprintf("%.1f", size)), gosx.Attr("height", fmt.Sprintf("%.1f", size)),
	)))
	for _, db := range []float64{-48, -36, -24, -12, 0} {
		x, y := xAt(db), yAt(db)
		nodes = append(nodes,
			gosx.El("line", gosx.Attrs(gosx.Attr("class", "dsp-grid"), gosx.Attr("x1", fmt.Sprintf("%.1f", padL)), gosx.Attr("y1", fmt.Sprintf("%.2f", y)), gosx.Attr("x2", fmt.Sprintf("%.1f", padL+size)), gosx.Attr("y2", fmt.Sprintf("%.2f", y)))),
			gosx.El("line", gosx.Attrs(gosx.Attr("class", "dsp-grid"), gosx.Attr("x1", fmt.Sprintf("%.2f", x)), gosx.Attr("y1", fmt.Sprintf("%.1f", padT)), gosx.Attr("x2", fmt.Sprintf("%.2f", x)), gosx.Attr("y2", fmt.Sprintf("%.1f", padT+size)))),
			gosx.El("text", gosx.Attrs(gosx.Attr("class", "dsp-axis-label"), gosx.Attr("x", fmt.Sprintf("%.1f", padL-4)), gosx.Attr("y", fmt.Sprintf("%.2f", y+3)), gosx.Attr("text-anchor", "end")), gosx.Text(fmt.Sprintf("%.0f", db))),
			gosx.El("text", gosx.Attrs(gosx.Attr("class", "dsp-axis-label"), gosx.Attr("x", fmt.Sprintf("%.2f", x)), gosx.Attr("y", fmt.Sprintf("%.1f", padT+size+13)), gosx.Attr("text-anchor", "middle")), gosx.Text(fmt.Sprintf("%.0f", db))),
		)
	}
	nodes = append(nodes, gosx.El("line", gosx.Attrs(
		gosx.Attr("class", "dsp-dyn-unity"),
		gosx.Attr("x1", fmt.Sprintf("%.2f", xAt(minDB))), gosx.Attr("y1", fmt.Sprintf("%.2f", yAt(minDB))),
		gosx.Attr("x2", fmt.Sprintf("%.2f", xAt(maxDB))), gosx.Attr("y2", fmt.Sprintf("%.2f", yAt(maxDB))),
	)))
	return nodes
}

// deviceModulatorRack displays project modulators and active routes for trackID
// in Device Dock, with quick LFO and Envelope Follower routing without editing text.
func (s *studioApp) deviceModulatorRack(v workspace, csrf, trackID string) []gosx.Node {
	if v.Project == nil {
		return nil
	}
	p := v.Project
	if p.Edition < 2 {
		return []gosx.Node{gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Modulators require an edition 2 score."))}
	}
	form := func(children ...gosx.Node) gosx.Node {
		return s.form(v, csrf, "session", "automation", append([]gosx.Node{hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation)}, children...)...)
	}

	routedSources := map[string]bool{}
	for _, route := range p.Routes {
		routedSources[route.Source] = true
	}

	var sourceRows []gosx.Node
	var existingLFOs []string
	var existingSources []string
	for _, src := range p.Modulators {
		existingSources = append(existingSources, src.ID)
		if src.Kind != "envelope" || src.Source != trackID {
			existingLFOs = append(existingLFOs, src.ID)
		}
		detail := src.Kind
		switch {
		case src.Kind == "envelope":
			detail = "follows " + src.Source
		case src.RateMicroHz > 0:
			detail = strconv.FormatFloat(float64(src.RateMicroHz)/1e6, 'f', -1, 64) + " Hz"
		case src.RateTicks > 0:
			detail = modulationPeriod(p.MeterMap(), src.RateTicks)
		}
		if src.Kind == "lfo" && src.Wave != "" {
			detail = src.Wave + " · " + detail
		}
		var remove gosx.Node = gosx.Fragment()
		if !routedSources[src.ID] {
			remove = form(hidden("action", "mod-source-edit"), hidden("operation", "remove"), hidden("source", src.ID), submit("", "", "Remove"))
		}
		sourceRows = append(sourceRows, gosx.El("li", gosx.Attrs(gosx.Attr("class", "mod-rack-source"), gosx.Attr("data-mod-rack-source", src.ID)),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "mod-rack-badge")), gosx.Text(strings.ToUpper(src.Kind))),
			gosx.El("strong", gosx.Text(src.ID)),
			gosx.El("span", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text(detail)),
			remove,
		))
	}
	if len(sourceRows) == 0 {
		sourceRows = append(sourceRows, gosx.El("li", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("No modulator sources yet.")))
	}

	var routeRows []gosx.Node
	trackPrefix := trackID + "."
	for _, route := range p.Routes {
		if !strings.HasPrefix(route.Target, trackPrefix) {
			continue
		}
		depth := automationValue(route.Depth)
		routeRows = append(routeRows, gosx.El("li", gosx.Attrs(gosx.Attr("class", "mod-rack-route"), gosx.Attr("data-mod-rack-route", route.Source+":"+route.Target+":"+route.Mode)),
			form(
				hidden("action", "mod-route"),
				hidden("source", route.Source),
				hidden("target", route.Target),
				hidden("mode", route.Mode),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "mod-rack-route-label")), gosx.Text(route.Source+" → "+strings.TrimPrefix(route.Target, trackPrefix)+" ("+route.Mode+")")),
				field("Depth", textInput("depth", depth)),
				submit("operation", "set", "Save"),
				submit("operation", "remove", "Remove Route"),
			),
		))
	}
	if len(routeRows) == 0 {
		routeRows = append(routeRows, gosx.El("li", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("No active routes on "+trackID+".")))
	}

	var targets []string
	var defaultDepth string
	for _, address := range project.ParamAddresses(p) {
		id, ok := kernel.FindParam(address.Param)
		if !ok || address.Track != trackID || !engine.RouteSupported(id) {
			continue
		}
		resolved, err := project.ResolveParameterPath(p, address.Address)
		if err != nil || resolved.OwnerKind != "track" || !engine.RouteSupported(resolved.ID) {
			continue
		}
		d := resolved.Descriptor
		if !d.Live || !d.Automatable || d.SmoothingMS <= 0 || d.Curve == "toggle" || d.Curve == "enum" || d.Unit == "enum" {
			continue
		}
		targets = append(targets, address.Address)
	}
	sort.Strings(targets)
	if len(targets) > 0 {
		if resolved, err := project.ResolveParameterPath(p, targets[0]); err == nil {
			defaultDepth = defaultModRouteDepth(resolved.Descriptor)
		}
	}

	var controls []gosx.Node
	controls = append(controls,
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "mod-rack"), gosx.Attr("data-mod-rack", trackID)),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "mod-rack-section")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "mod-rack-heading")), gosx.Text("Sources")),
				gosx.El("ul", gosx.Attrs(gosx.Attr("class", "mod-rack-list mod-rack-sources")), gosx.Fragment(sourceRows...)),
			),
			gosx.El("div", gosx.Attrs(gosx.Attr("class", "mod-rack-section")),
				gosx.El("span", gosx.Attrs(gosx.Attr("class", "mod-rack-heading")), gosx.Text("Routes on "+trackID)),
				gosx.El("ul", gosx.Attrs(gosx.Attr("class", "mod-rack-list mod-rack-routes")), gosx.Fragment(routeRows...)),
			),
		),
	)

	if len(targets) == 0 {
		controls = append(controls, gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("No routable parameters on "+trackID+".")))
		return controls
	}

	lfoSourceChoices := append([]string{"new"}, existingLFOs...)
	lfoSourceOptions := make([]gosx.Node, 0, len(lfoSourceChoices))
	for _, choice := range lfoSourceChoices {
		label := choice
		if choice == "new" {
			label = "New LFO"
		}
		lfoSourceOptions = append(lfoSourceOptions, gosx.El("option", gosx.Attrs(gosx.Attr("value", choice)), gosx.Text(label)))
	}
	lfoForm := form(
		hidden("action", "mod-rack-lfo"),
		hidden("track", trackID),
		field("Source", gosx.El("select", gosx.Attrs(gosx.Attr("name", "source")), gosx.Fragment(lfoSourceOptions...))),
		field("Target", selectInput("target", targets[0], targets)),
		field("Wave", selectInput("wave", "sine", []string{"sine", "triangle", "square", "sample-hold"})),
		field("Rate", selectInput("rate", "1/4", []string{"1/16", "1/8", "1/4", "1/2", "1bars", "2bars", "4bars"})),
		field("Mode", selectInput("mode", "add", []string{"add", "multiply"})),
		field("Depth", textInput("depth", defaultDepth)),
		submit("", "", "Add LFO Route"),
	)
	lfoDetails := gosx.El("details", gosx.Attrs(gosx.Attr("class", "mod-rack-add"), gosx.Attr("data-mod-rack-add", "lfo")),
		gosx.El("summary", gosx.Text("+ Add LFO Route")),
		lfoForm,
	)

	var otherTracks []string
	for _, t := range p.Tracks {
		if t.ID != trackID {
			otherTracks = append(otherTracks, t.ID)
		}
	}
	var envDetails gosx.Node
	if len(otherTracks) > 0 {
		envForm := form(
			hidden("action", "mod-rack-env"),
			hidden("track", trackID),
			field("Follow track", selectInput("follow", otherTracks[0], otherTracks)),
			field("Target", selectInput("target", targets[0], targets)),
			field("Mode", selectInput("mode", "add", []string{"add", "multiply"})),
			field("Depth", textInput("depth", defaultDepth)),
			submit("", "", "Add Envelope Route"),
		)
		envDetails = gosx.El("details", gosx.Attrs(gosx.Attr("class", "mod-rack-add"), gosx.Attr("data-mod-rack-add", "envelope")),
			gosx.El("summary", gosx.Text("+ Add Envelope Route")),
			envForm,
		)
	} else {
		envDetails = gosx.El("p", gosx.Attrs(gosx.Attr("class", "muted")), gosx.Text("Add another track to wire an Envelope Follower."))
	}
	_ = existingSources

	controls = append(controls, gosx.El("div", gosx.Attrs(gosx.Attr("class", "mod-rack-actions")), lfoDetails, envDetails))
	return controls
}

func defaultModRouteDepth(d paramdefs.Descriptor) string {
	span := d.Max - d.Min
	step := span * 0.15
	if step <= 0 {
		step = 0.2
	}
	switch d.Unit {
	case "Hz":
		return strconv.FormatFloat(math.Round(step), 'f', -1, 64) + "Hz"
	case "dB":
		return strconv.FormatFloat(math.Round(step*10)/10, 'f', -1, 64) + "dB"
	case "ms":
		return strconv.FormatFloat(math.Round(step*10)/10, 'f', -1, 64) + "ms"
	default:
		return strconv.FormatFloat(math.Round(step*100)/100, 'f', -1, 64)
	}
}
