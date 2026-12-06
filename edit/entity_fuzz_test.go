package edit

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// entityIntentKinds lists every registered kind whose struct has a field
// with the JSON name "entity".
func entityIntentKinds() []string {
	var kinds []string
	for _, kind := range Kinds() {
		t := reflect.TypeOf(registry[kind]()).Elem()
		for i := 0; i < t.NumField(); i++ {
			if strings.Split(t.Field(i).Tag.Get("json"), ",")[0] == "entity" {
				kinds = append(kinds, kind)
				break
			}
		}
	}
	return kinds
}

func TestSetParamEmptyOwnerRefusedNotPanic(t *testing.T) {
	for _, source := range []string{mixerScore, "cicada 2\n\ntrack bass acid {}\n"} {
		_, err := applyOne(t, []byte(source), Options{}, &SetParam{Entity: "param:.level", Value: json.RawMessage(`"-7dB"`)})
		var reason *ReasonError
		var located *IntentError
		if !errors.As(err, &reason) || reason.Reason != "empty_name" || reason.Field != "entity" || !errors.As(err, &located) || located.Field != "entity" {
			t.Fatalf("got %v", err)
		}
	}
}

func TestApplyRecoversHandlerPanic(t *testing.T) {
	handlers["paniccheck"] = func(*Context, Intent) error { panic("boom") }
	defer delete(handlers, "paniccheck")
	_, err := Apply([]byte("cicada 2\n"), Envelope{Version: EnvelopeVersion, Intents: []Intent{&panicIntent{}}}, Options{Compiler: parseCompiler{}})
	if err == nil || !strings.HasPrefix(err.Error(), "internal error in paniccheck handler:") {
		t.Fatalf("got %v", err)
	}
}

type panicIntent struct{}

func (*panicIntent) Kind() string { return "paniccheck" }

func TestDeclarationRefusesEmptyName(t *testing.T) {
	if _, _, err := declaration([]byte("cicada 2\n"), []string{"track_decl"}, ""); err == nil {
		t.Fatal("empty name accepted")
	}
}

func FuzzIntentEntity(f *testing.F) {
	kinds := entityIntentKinds()
	if len(kinds) == 0 {
		f.Fatal("no kinds with an entity field")
	}
	sources := []string{mixerScore, "track bass acid {}\npattern p acid { 1 . 5 . }\nscene main { bass=p }\nsong { main*2 }\n"}
	for _, entity := range []string{"param:.level", "track:", ":", "param:..", "param:bass.", "param:" + strings.Repeat("a", 64<<10), "track:" + strings.Repeat("é", 32<<10), "track:\xff\xfe\x80", "step:p/", "bus:", "fx:/", "setting:/"} {
		for k := range kinds {
			f.Add(k, 0, entity)
			f.Add(k, 1, entity)
		}
	}
	f.Fuzz(func(t *testing.T, k, s int, entity string) {
		kind := kinds[(k%len(kinds)+len(kinds))%len(kinds)]
		source := sources[(s%len(sources)+len(sources))%len(sources)]
		body, err := json.Marshal(map[string]any{"kind": kind, "entity": entity})
		if err != nil {
			return
		}
		intent, err := decodeIntent(body)
		if err != nil {
			return
		}
		_, err = Apply([]byte(source), Envelope{Version: EnvelopeVersion, Intents: []Intent{intent}}, Options{Compiler: parseCompiler{}})
		if err != nil && strings.Contains(err.Error(), "internal error") {
			t.Fatalf("%s %q: %v", kind, entity, err)
		}
	})
}
