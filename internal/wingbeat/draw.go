package wingbeat

import (
	"image"
	"math"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

const tau = 2 * math.Pi

type rgb struct{ r, g, b float64 }

func (a rgb) mix(b rgb, w float64) rgb {
	return rgb{lerp(a.r, b.r, w), lerp(a.g, b.g, w), lerp(a.b, b.b, w)}
}

// Round explicitly so an arm64 fused multiply-add cannot move a channel
// across a byte boundary. Endpoints must reproduce the unmixed preset.
func lerp(a, b, w float64) float64 { return float64(a*(1-w)) + float64(b*w) }

type style struct {
	ink                      [5]rgb
	fold, twist, lift, orbit float64
}

var Presets = []string{"Iris", "Ember", "Tidal", "Halo"}
var styles = map[string]style{
	"Iris":  {[5]rgb{{19, 240, 210}, {72, 187, 255}, {142, 144, 255}, {249, 142, 237}, {255, 153, 91}}, 1, 1, 0, 0},
	"Ember": {[5]rgb{{255, 74, 35}, {255, 120, 85}, {255, 58, 142}, {249, 189, 62}, {255, 211, 117}}, 1.65, 1.7, .17, .18},
	"Tidal": {[5]rgb{{49, 144, 255}, {41, 227, 253}, {53, 239, 178}, {151, 238, 107}, {112, 218, 255}}, .52, .48, -.13, -.29},
	"Halo":  {[5]rgb{{171, 93, 255}, {255, 132, 205}, {182, 184, 255}, {74, 197, 255}, {238, 194, 255}}, .85, 1.3, .04, 1},
}

func (m Mix) style() style {
	a, b, w := styles[m.A], styles[m.B], m.Position
	for i := range a.ink {
		a.ink[i] = a.ink[i].mix(b.ink[i], w)
	}
	a.fold = lerp(a.fold, b.fold, w)
	a.twist = lerp(a.twist, b.twist, w)
	a.lift = lerp(a.lift, b.lift, w)
	a.orbit = lerp(a.orbit, b.orbit, w)
	return a
}

// Canvas is owned by one viewer or export. Reuse the shaded field and pixels.
type Canvas struct {
	dst   *image.RGBA
	sky   []byte
	w, h  int
	scale float64
}

func NewCanvas(width int) *Canvas {
	h := width * 9 / 16
	dst := image.NewRGBA(image.Rect(0, 0, width, h))
	c := &Canvas{dst: dst, sky: make([]byte, len(dst.Pix)), w: width, h: h, scale: float64(width) / 960}
	for y := 0; y < h; y++ {
		for x := 0; x < width; x++ {
			dx, dy := float64(x-width/2)/float64(width), float64(y-h/2)/float64(h)
			light := detmath.Exp(-14 * (float64(dx*dx) + float64(.7*dy*dy)))
			i := y*dst.Stride + x*4
			c.sky[i], c.sky[i+1], c.sky[i+2], c.sky[i+3] = byte(2+float64(16*light)), byte(5+float64(26*light)), byte(14+float64(28*light)), 255
		}
	}
	return c
}

func (c *Canvas) add(x, y int, ink rgb, a float64) {
	if uint(x) >= uint(c.w) || uint(y) >= uint(c.h) {
		return
	}
	i := 4 * (c.w*y + x)
	p := c.dst.Pix[i : i+3]
	p[0] = byte(min(255, int(p[0])+int(ink.r*a)))
	p[1] = byte(min(255, int(p[1])+int(ink.g*a)))
	p[2] = byte(min(255, int(p[2])+int(ink.b*a)))
}

func (c *Canvas) point(x, y float64, ink rgb, a float64) {
	i, j := int(math.Floor(x)), int(math.Floor(y))
	dx, dy := x-float64(i), y-float64(j)
	c.add(i, j, ink, a*(1-dx)*(1-dy))
	c.add(i+1, j, ink, a*dx*(1-dy))
	c.add(i, j+1, ink, a*(1-dx)*dy)
	c.add(i+1, j+1, ink, a*dx*dy)
}

func subpixel(x float64) float64 { return float64(math.Round(x*4096) / 4096) }

// Sample uniformly along the major axis with subpixel coverage.
func (c *Canvas) line(x, y, u, v float64, ink rgb, a float64) {
	// Snap vertices to 1/4096 pixel before selecting an integer sample
	// count. Near-axis curves can otherwise pick a different step count.
	x, y, u, v = subpixel(x), subpixel(y), subpixel(u), subpixel(v)
	dx, dy := u-x, v-y
	n := math.Max(math.Abs(dx), math.Abs(dy))
	steps := math.Ceil(n)
	if steps == 0 {
		return
	}
	dx /= steps
	dy /= steps
	a *= n / steps
	for i := 0; i < int(steps); i++ {
		c.point(x, y, ink, a)
		x += dx
		y += dy
	}
}

func (c *Canvas) glow(x, y, r float64, ink rgb, a float64) {
	x, y, r = subpixel(x), subpixel(y), subpixel(r)
	for j := int(y - r); j <= int(y+r); j++ {
		dy := (float64(j) - y) / r
		for i := int(x - r); i <= int(x+r); i++ {
			dx := (float64(i) - x) / r
			v := 1 - float64(dy*dy) - float64(dx*dx)
			if v > 0 {
				c.add(i, j, ink, a*v*v*v)
			}
		}
	}
}

func (c *Canvas) ring(r, h, rot float64, ink rgb, a float64) {
	s, b := detmath.Sincos(rot)
	var px, py float64
	for i := 0; i <= 128; i++ {
		y, x := detmath.Sincos(float64(i) * tau / 128)
		u, v := float64(c.w/2)+float64(r*(float64(x*b)-float64(y*h*s))), float64(c.h/2)+float64(r*(float64(x*s)+float64(y*h*b)))
		if i != 0 {
			c.line(px, py, u, v, ink, a)
		}
		px, py = u, v
	}
}

func (c *Canvas) Draw(f Frame, m Mix) *image.RGBA {
	copy(c.dst.Pix, c.sky)
	st := m.style()
	ink := st.ink
	cx, cy := float64(c.w/2), float64(c.h/2)
	r := 370 * c.scale
	t := f.phase
	white := rgb{239, 250, 255}
	if f.Live {
		// A rack change sends a ripple out through the ribbons. The sound
		// itself keeps shaping them after the control has stopped moving.
		move := float64(f.Movement)
		st.twist += float64(.62*move) + float64(.35*float64(f.Brightness))
		st.fold += float64(.32 * float64(f.Level))
		r *= .94 + float64(.1*float64(f.Level))
		if move > 0 {
			c.ring(r*(.9-float64(.74*move)), .62, .35*detmath.Sin(t), ink[2].mix(white, .4), .78*move)
		}
	}
	seed := uint32(51)
	random := func() float64 { seed = 1664525*seed + 1013904223; return float64(seed) / 4294967296 }
	for i := 0; i < 780; i++ {
		a := float64(random()*tau) + float64(t*detmath.Cos(float64(i)))
		d := r * (.16 + float64(1.27*random()))
		c.point(cx+float64(d*detmath.Cos(a)), cy+float64(.73*d*detmath.Sin(a)), ink[i%4], .09+float64(.68*random()*random()))
	}
	for _, hit := range f.hits[:min(64, len(f.hits))] {
		k := hit.age / 1.6
		if hit.pitch <= 36 {
			c.ring(r*(.11+float64(.57*k)), 1, 0, ink[4], hit.strength*.6*(1-k)*(1-k))
		} else if k < .45 {
			c.ring(r*(.31+float64(.85*k)), .28, .35*detmath.Sin(float64(hit.pitch)+t), ink[0], hit.strength*.44*(.45-k))
		}
	}
	for k, n := range f.wings {
		phi := float64((n.pitch-63)*.073) + float64(2*t)
		lean := float64((float64(k)-float64(float64(len(f.wings)-1)*.5))*.15) + float64(.05*detmath.Sin(phi)) + float64(.038*detmath.Sin(2*t)) - st.lift
		span := .82 + float64(.19*detmath.Tanh((n.pitch-63)/15)) + float64(.04*detmath.Cos(float64(4*t)+float64(k))) + float64(.07*n.strength)
		color := ink[k%4]
		for _, sign := range []float64{-1, 1} {
			c.glow(cx+float64(sign*r*span*.72), cy+float64(r*lean), .36*r, color, .052*n.strength)
			const strands = 28
			for j := 0; j <= strands; j++ {
				q := float64(j)/strands - .5
				glint := detmath.Pow(.5+float64(.5*detmath.Cos(float64(2*tau*q)-float64(6*t)+float64(k))), 5)
				alpha := .125 + float64(.2*glint)
				if j == 0 || j == strands {
					alpha = .78
				}
				bead := int(math.Round(112 * math.Mod(.16+float64(t/tau*4)+float64((q+.5)*.41)+float64(.19*float64(k)), 1)))
				var px, py float64
				for step := 0; step <= 112; step++ {
					a := math.Pi * float64(step) / 112
					w, b := detmath.Sincos(a)
					z := detmath.Sin(float64(3*a) + phi + float64(sign*.19) + float64(q*1.8))
					swirl := .05 * detmath.Cos(float64(5*a)+float64(4*t)+float64(q*2.3)+float64(k))
					x := .026 + float64(span*w*(1+float64(.15*q)+float64(.082*z))) + float64(swirl*w*w) + float64(.029*b)
					y := float64(w*(lean+float64(.14*q)+float64(.192*b)+float64(.146*z*st.fold)+float64(.105*detmath.Sin(float64(2*a)-float64(q*2.7)+float64(phi*.5)+float64(sign*.14))))) + float64(.054*b) + float64(.019*detmath.Sin(float64(t*4)+float64(k)))
					rot := float64(st.orbit*(float64(1.62*b)+float64(.45*detmath.Sin(2*t+q)))) + float64((st.twist-1)*.46*z)
					s, d := detmath.Sincos(rot)
					x, y = float64(x*d)-float64(y*s), float64(x*s)+float64(y*d)
					u, v := cx+float64(sign*r*x), cy+r*y/(1+float64(.68*y*y))
					if step != 0 {
						hue := color.mix(ink[(k+1)%4], max(0, 1-float64(w*1.75))).mix(white, float64(glint*.25))
						c.line(px, py, u, v, hue, alpha*n.strength*min(1.65, c.scale))
					}
					if j%4 == 0 && step == bead {
						c.glow(u, v, max(1.6, 2.1*c.scale), white, n.strength*(.65+float64(.45*glint)))
					}
					px, py = u, v
				}
			}
		}
	}
	for i := 0; i < 140; i++ {
		a := float64(float64(i)*2.39996) + float64(3*t)
		d := r * (.37 + float64(.26*random()) + float64(.07*f.shimmer))
		c.point(cx+float64(1.44*d*detmath.Cos(a)), cy+float64(.78*d*detmath.Sin(a)), ink[4], .26+f.shimmer)
	}
	core := r * (.087 + float64(.048*f.bass) + float64(.022*f.pulse))
	c.glow(cx, cy, 2.55*core, ink[4], .26+float64(.27*f.pulse))
	// Occlude the roots of the ribbons inside the nucleus.
	for y := -int(core); y <= int(core); y++ {
		for x := -int(core); x <= int(core); x++ {
			if float64(x*x+y*y) > .81*core*core {
				continue
			}
			i := 4 * ((c.h/2+y)*c.w + c.w/2 + x)
			for j := i; j < i+3; j++ {
				c.dst.Pix[j] = c.dst.Pix[j]/10 + 9
			}
		}
	}
	for j := 0; j < 24; j++ {
		a := float64(j) / 24
		c.ring(core*(.91+float64(.1*detmath.Cos(float64(tau*a)+float64(4*t)))), .35+float64(.62*a), float64(tau*a)+float64(2*t), ink[4], .2+float64(.39*a))
	}
	c.glow(cx, cy, core*.88, ink[4], .45+float64(.4*f.bass))
	c.glow(cx, cy, 4*c.scale, white, 1.6+f.pulse)
	return c.dst
}
