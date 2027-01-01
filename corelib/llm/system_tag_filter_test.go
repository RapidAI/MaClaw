package llm

import "testing"

func TestStripAllExtraRemovesLeakedSystemPromptTags(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "pure system tag becomes empty",
			in:   "<system>Got it. When the build finishes on its own, tell the tester bot.</system>",
			want: "",
		},
		{
			name: "system tag prefix keeps prose",
			in:   "<system>internal note</system>\n好的，安装包已经打好了。",
			want: "好的，安装包已经打好了。",
		},
		{
			name: "system-reminder tag stripped case-insensitively",
			in:   "<SYSTEM-REMINDER>do not expose</SYSTEM-REMINDER>\n\n测试全部通过。",
			want: "测试全部通过。",
		},
		{
			name: "preserves system tag inside fenced code block",
			in:   "示例：\n```xml\n<system>config</system>\n```",
			want: "示例：\n```xml\n<system>config</system>\n```",
		},
		{
			name: "preserves inline code span while stripping leaked outer tag",
			in:   "<system>leaked</system>请检查 `<system>` 标签。",
			want: "请检查 `<system>` 标签。",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripAllExtra(tc.in); got != tc.want {
				t.Fatalf("StripAllExtra(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
