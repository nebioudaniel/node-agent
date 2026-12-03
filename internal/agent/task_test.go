package agent

import "testing"

func TestParseSSELine(t *testing.T) {
	cases := []struct {
		line string
		text string
		done bool
		err  bool
	}{
		{`data: {"choices":[{"delta":{"content":"hi"}}]}`, "hi", false, false},
		{`data: {"choices":[{"delta":{"content":""}}]}`, "", false, false},
		{`data: [DONE]`, "", true, false},
		{``, "", false, false},
		{`: comment`, "", false, false},
		{`data: {bad`, "", false, true},
	}
	for _, c := range cases {
		txt, done, err := parseSSELine(c.line)
		if txt != c.text || done != c.done || (err != nil) != c.err {
			t.Errorf("line=%q got %q %v %v", c.line, txt, done, err)
		}
	}
}
