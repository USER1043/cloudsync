package notify

import "testing"

func TestClickOpens(t *testing.T) {
	var opened string
	open := func(what string) func(string) { return func(string) { opened = what } }
	one, two := Message{Key: "a", Open: open("a")}, Message{Key: "b", Open: open("b")}
	for _, c := range []struct {
		name   string
		live   []Message
		window func(string)
		want   string
	}{
		{"one", []Message{one}, open("window"), "a"},
		{"several", []Message{one, two}, open("window"), "window"},
		{"several, no window", []Message{one, two}, nil, "b"},
		{"an old one, since cleared", nil, open("window"), "window"},
		{"nothing to open", nil, nil, ""},
	} {
		opened = ""
		if f := clickOpens(c.live, c.window); f != nil {
			f("")
		}
		if opened != c.want {
			t.Errorf("%s: opened %q, want %q", c.name, opened, c.want)
		}
	}
}
