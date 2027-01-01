// Copyright 2025 bazelbump authors
// SPDX-License-Identifier: Apache-2.0

package bazelrc

import (
	"reflect"
	"testing"
)

func TestScan(t *testing.T) {
	type statement struct {
		Values, Raw []string
		Lines       []int
		Comment     string
	}
	tests := []struct {
		name, in string
		want     []statement
	}{
		{name: "empty", in: ""},
		{
			name: "quotes and escapes",
			in:   `build --a="x y" --b='#' --c=d\ e "" # why` + "\n",
			want: []statement{{
				Values:  []string{"build", "--a=x y", "--b=#", "--c=d e"},
				Raw:     []string{"build", `--a="x y"`, "--b='#'", `--c=d\ e`},
				Lines:   []int{1, 1, 1, 1},
				Comment: "# why",
			}},
		},
		{
			name: "trailing whitespace is stripped first",
			in:   "a \\ \r\nb \"c \v\f\r\nd\ve",
			want: []statement{
				{Values: []string{"a"}, Raw: []string{"a"}, Lines: []int{1}},
				{Values: []string{"b", "c"}, Raw: []string{"b", `"c`}, Lines: []int{2, 2}},
				{Values: []string{"d\ve"}, Raw: []string{"d\ve"}, Lines: []int{3}},
			},
		},
		{
			name: "leading whitespace and a final escape",
			in:   "\v\f a=x\\ \r\nb",
			want: []statement{
				{Values: []string{"a=x"}, Raw: []string{`a=x\`}, Lines: []int{1}},
				{Values: []string{"b"}, Raw: []string{"b"}, Lines: []int{2}},
			},
		},
		{
			name: "continuations",
			in:   "build \\\r\n  --a \\\r\n  --b#c\r\n",
			want: []statement{{
				Values:  []string{"build", "--a", "--b"},
				Raw:     []string{"build", "--a", "--b"},
				Lines:   []int{1, 2, 3},
				Comment: "#c",
			}},
		},
		{
			name: "a continued comment swallows the next line",
			in:   "# x \\\nbuild --a\ntest",
			want: []statement{
				{Comment: "# x build --a"},
				{Values: []string{"test"}, Raw: []string{"test"}, Lines: []int{3}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []statement
			for _, st := range Scan([]byte(tt.in)) {
				s := statement{Comment: st.Comment}
				for _, w := range st.Words {
					s.Values = append(s.Values, w.Value)
					s.Raw = append(s.Raw, tt.in[w.Start:w.End])
					s.Lines = append(s.Lines, w.Line)
				}
				got = append(got, s)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}
