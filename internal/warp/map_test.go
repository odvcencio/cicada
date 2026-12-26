package warp

import "testing"

func TestMap(t *testing.T) {
	for _, text := range []string{"0:0", "30:15,200:200", "120:100,100:150", "80:40,100:99", "42:9,100:100", "100:201", "100:49", "-1:1", "1:1,", "100:1:2", "1:20,100:100", "100:99999999999999999999999999"} {
		if _, err := Parse(text, 100); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
	m, err := Parse("30:15,100:130", 100)
	if err != nil || m.String() != "30:15,100:130" || m.Frame(20) != 10 || m.Frame(30) != 15 || m.Frame(100) != 130 {
		t.Fatal(m, err)
	}
}
