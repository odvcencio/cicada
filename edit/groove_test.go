package edit_test

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/seq"
)

func TestApplyGrooveRepeatsSparseGuideAndPreservesTouch(t *testing.T) {
	source := strings.Replace(scalePerformanceScore, "arrange {", `pattern pocket performance length=960ticks {
 note 43 at=47ticks length=64ticks velocity=80;
 note 50 at=47ticks length=64ticks velocity=90;
}
arrange {`, 1)
	for _, newline := range []string{"\n", "\r\n"} {
		data := []byte(strings.ReplaceAll(source, "\n", newline))
		original := bytes.Clone(data)
		res, err := applyM5(t, data, &edit.ApplyGroove{Entity: "pattern:phrase", Guide: "pocket", StepTicks: 240, Timing: 50, Velocity: 50})
		if err != nil {
			t.Fatal(err)
		}
		p := res.Plan.Patterns[0]
		a, b := p.Performance.Notes[0], p.Performance.Notes[1]
		if p.Transpose != 12 || p.Performance.LengthTicks != 3840 || a.Tick != 32 || a.EndTick != 735 || b.Tick != 34 || b.EndTick != 1335 || a.Velocity != 98 || b.Velocity != 82 || a.Group != 1 || a.Note != 60 || b.Note != 64 || a.Expressions[3].Tick != 703 || p.Performance.Groups[0].Points[3].Tick != 960 {
			t.Fatalf("lost timing or expression %+v", p.Performance)
		}
		if !bytes.Equal(data, original) || !bytes.HasSuffix(res.Source, original[bytes.Index(original, []byte("pattern pocket")):]) {
			t.Fatal("changed guide or input")
		}
	}
}

func TestApplyGrooveCells(t *testing.T) {
	note := func(tick int64, v uint8) seq.PerformedNote {
		return seq.PerformedNote{Tick: tick, EndTick: tick + 60, Note: 60, Velocity: v}
	}
	target := &seq.Performance{LengthTicks: 1920, Notes: []seq.PerformedNote{note(0, 51), note(240, 87), note(480, 97), note(1200, 91)}}
	guide := &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{note(275, 60), note(459, 100)}}
	opt := edit.ApplyGroove{Entity: "pattern:keys", Guide: "hats", StepTicks: 240, Timing: 50, Velocity: 50}
	out, err := opt.Preview(target, guide)
	if err != nil {
		t.Fatal(err)
	}
	want := []seq.PerformedNote{note(0, 51), note(258, 73), note(469, 99), note(1218, 75)}
	if !reflect.DeepEqual(out.Notes, want) || target.Notes[1].Tick != 240 || guide.Notes[0].Velocity != 60 {
		t.Fatalf("got %+v", out)
	}
	opt.Timing = 0
	out, err = opt.Preview(target, guide)
	if err != nil || out.Notes[1].Tick != 240 || out.Notes[1].Velocity != 73 {
		t.Fatal(out, err)
	}
	opt.Velocity, opt.Timing = 0, 100
	out, err = opt.Preview(target, guide)
	if err != nil || out.Notes[2].Tick != 459 || out.Notes[2].Velocity != 97 {
		t.Fatal(out, err)
	}
	opt.Guide, opt.Swing = "", 75
	out, err = opt.Preview(target, nil)
	if err != nil || out.Notes[1].Tick != 360 || out.Notes[3].Tick != 1320 {
		t.Fatal(out, err)
	}
	opt.Swing = 50
	straight, err := opt.Preview(out, nil)
	if err != nil || !reflect.DeepEqual(straight, target) {
		t.Fatal(straight, err)
	}
}

func TestApplyGrooveRejectsUnsafeMoves(t *testing.T) {
	target := &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{{Tick: 240, EndTick: 459, Note: 60, Velocity: 77}, {Tick: 480, EndTick: 960, Note: 60, Velocity: 90}}}
	guide := &seq.Performance{LengthTicks: 960, Notes: []seq.PerformedNote{{Tick: 265, EndTick: 310, Note: 47, Velocity: 100}, {Tick: 510, EndTick: 650, Note: 46, Velocity: 70}}}
	opt := edit.ApplyGroove{Entity: "pattern:keys", StepTicks: 240, Timing: 100, Guide: "guide"}
	for _, tc := range []struct {
		reason string
		mutate func(*edit.ApplyGroove)
	}{
		{"outside_loop", func(*edit.ApplyGroove) {}},
		{"overlap", func(op *edit.ApplyGroove) { op.Guide = ""; op.Swing = 60 }},
		{"invalid_grid", func(op *edit.ApplyGroove) { op.StepTicks = 17 }},
		{"invalid_amount", func(op *edit.ApplyGroove) { op.Timing = 0 }},
		{"invalid_amount", func(op *edit.ApplyGroove) { op.Velocity = 101 }},
		{"invalid_guide", func(op *edit.ApplyGroove) { op.Guide = "keys" }},
		{"invalid_guide", func(op *edit.ApplyGroove) { op.Swing = 54 }},
		{"unchanged", func(op *edit.ApplyGroove) { op.Guide = ""; op.Swing = 50 }},
	} {
		op := opt
		tc.mutate(&op)
		out, err := op.Preview(target, guide)
		var why *edit.ReasonError
		if out != nil || !errors.As(err, &why) || why.Reason != tc.reason || target.Notes[0].Tick != 240 {
			t.Fatalf("want %s, got %+v, %v", tc.reason, out, err)
		}
	}
}
