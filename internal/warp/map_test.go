package warp

import "testing"

func TestMap(t *testing.T) {
	for _, text := range []string{"0:0", "30:15,200:200", "120:100,100:150", "80:40,100:40", "42:20,100:10", "100:0", "100:1073741825", "-1:1", "1:1,", "100:1:2", "1:20,100:20", "100:99999999999999999999999999"} {
		if _, err := Parse(text, 100); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
	for _, text := range []string{"1:20,100:100", "1:1,100:2", "100:1", "100:1073741824", "99:1,100:1073741824"} {
		m, err := Parse(text, 100)
		if err != nil || m.String() != text || m.Frame(100) != m.Duration() || m.Source(m.Duration()) != 100 {
			t.Fatal(text, m, err)
		}
	}
	m, err := Parse("30:15,100:130", 100)
	if err != nil || m.String() != "30:15,100:130" || m.Frame(20) != 10 || m.Frame(30) != 15 || m.Frame(100) != 130 {
		t.Fatal(m, err)
	}
}
