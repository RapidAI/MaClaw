package guinav

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCreateTaskCanonical(t *testing.T) {
	got, ok := Canonical("maclaw://nav/create-task?type=CHAT&place=LOCAL&cmd=hello+world")
	want := "maclaw://nav/create-task?cmd=hello+world&place=local&type=chat"
	if !ok || got != want {
		t.Fatalf("local = %q %v", got, ok)
	}
	remote := "maclaw://nav/create-task?user=root&type=coding&port=022&place=remote&pass=p%40ss&host=10.0.0.8&dir=%2Fsrv%2Fapp&cmd=fix+it"
	got, ok = Canonical(remote)
	want = "maclaw://nav/create-task?cmd=fix+it&dir=%2Fsrv%2Fapp&host=10.0.0.8&pass=p%40ss&place=remote&port=22&type=coding&user=root"
	if !ok || got != want {
		t.Fatalf("remote = %q %v", got, ok)
	}
	task, ok := ParseCreateTask(got)
	if !ok || task.Password != "p@ss" || task.Port != 22 || task.WorkDir != "/srv/app" || task.Command != "fix it" {
		t.Fatalf("parsed remote = %+v %v", task, ok)
	}
	star, ok := FormatCreateTask(CreateTask{Place: "local", Type: "chat", Command: "a*b"})
	if !ok || star != "maclaw://nav/create-task?cmd=a%2Ab&place=local&type=chat" {
		t.Fatalf("star = %q %v", star, ok)
	}
	hello, ok := FormatCreateTask(CreateTask{Place: "cloud", Type: "coding", Command: "你好"})
	if !ok || hello != "maclaw://nav/create-task?cmd=%E4%BD%A0%E5%A5%BD&place=cloud&type=coding" {
		t.Fatalf("unicode = %q %v", hello, ok)
	}
	mixed, ok := ParseCreateTask("MACLAW://NAV/create-task?PLACE=local&TYPE=chat&CMD=AbC")
	if !ok || mixed.Command != "AbC" || mixed.Place != "local" {
		t.Fatalf("case = %+v %v", mixed, ok)
	}
	if URL("create-task") != "" {
		t.Fatal("bare URL must stay empty")
	}
	if _, ok := Parse("maclaw://nav/create-task"); ok {
		t.Fatal("bare id must not parse as a page")
	}
}

func TestCreateTaskRejects(t *testing.T) {
	samples := []string{
		"maclaw://nav/create-task",
		"maclaw://nav/create-task?cmd=hi&place=local&type=chat&extra=1",
		"maclaw://nav/create-task?cmd=hi&cmd=again&place=local&type=chat",
		"maclaw://nav/create-task?cmd=hi&CMD=again&place=local&type=chat",
		"maclaw://nav/create-task?cmd=hi&place=remote&type=chat&host=10.0.0.8&port=22&user=root&pass=a&dir=/srv",
		"maclaw://nav/create-task?cmd=hi&place=local&type=chat&host=10.0.0.8",
		"maclaw://nav/create-task?cmd=hi&place=remote&type=coding&host=10.0.0.8&port=22&user=root&pass=a",
		"maclaw://nav/create-task?cmd=hi&place=local&type=chat&port=%2B22",
		"maclaw://nav/create-task?cmd=hi&place=remote&type=coding&host=bad+host&port=22&user=root&pass=a&dir=/srv",
		"maclaw://nav/create-task?cmd=hi&place=remote&type=coding&host=10.0.0.8/x&port=22&user=root&pass=a&dir=/srv",
		"maclaw://nav/create-task?cmd=hi&place=remote&type=coding&host=10.0.0.8&port=0&user=root&pass=a&dir=/srv",
		"maclaw://nav/create-task?cmd=hi&place=remote&type=coding&host=10.0.0.8&port=65536&user=root&pass=a&dir=/srv",
		"maclaw://nav/create-task?cmd=hi&place=remote&type=coding&host=10.0.0.8&port=%2B22&user=root&pass=a&dir=/srv",
		"maclaw://nav/create-task?cmd=hello%0Aworld&place=local&type=chat",
		"maclaw://nav/create-task?cmd=hi&place=local&type=chat#x",
		"maclaw://user:secret@nav/create-task?cmd=hi&place=local&type=chat",
		"maclaw://nav/create-task?cmd=hi;place=local&type=chat",
		"maclaw://nav/create-task/extra?cmd=hi&place=local&type=chat",
	}
	for _, raw := range samples {
		if _, ok := Canonical(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestCreateTaskLinkCap(t *testing.T) {
	prefix := "maclaw://nav/create-task?cmd="
	suffix := "&place=local&type=chat"
	room := 500 - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(suffix)
	okTask := CreateTask{Place: "local", Type: "chat", Command: strings.Repeat("a", room)}
	got, ok := FormatCreateTask(okTask)
	if !ok || utf8.RuneCountInString(got) != 500 {
		t.Fatalf("cap fit = %d %v", utf8.RuneCountInString(got), ok)
	}
	if _, ok := Canonical(got); !ok {
		t.Fatal("exactly 500 runes must be stored")
	}
	okTask.Command = strings.Repeat("a", room+1)
	if _, ok := FormatCreateTask(okTask); ok {
		t.Fatal("501 runes must be rejected")
	}
	if _, ok := Canonical(LinkPrefix + "create-task?cmd=" + strings.Repeat("a", room+1) + suffix); ok {
		t.Fatal("canonical must reject the over-long link")
	}
}
