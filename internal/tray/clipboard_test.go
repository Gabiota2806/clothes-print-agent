//go:build linux

package tray

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"testing"
)

type fakeClipboardRunner struct {
	available map[string]string
	runErrs   map[string]error
	lookCalls []string
	runCalls  []clipboardCommand
	lastStdin string
}

func (f *fakeClipboardRunner) LookPath(file string) (string, error) {
	f.lookCalls = append(f.lookCalls, file)
	if path, ok := f.available[file]; ok {
		return path, nil
	}
	return "", exec.ErrNotFound
}

func (f *fakeClipboardRunner) RunWithInput(_ context.Context, name string, args []string, stdin string) error {
	f.runCalls = append(f.runCalls, clipboardCommand{name: name, args: args})
	f.lastStdin = stdin
	if err, ok := f.runErrs[name]; ok {
		return err
	}
	return nil
}

func TestLinuxClipboardWaylandUsesWlCopyFirst(t *testing.T) {
	runner := &fakeClipboardRunner{
		available: map[string]string{
			"wl-copy": "/usr/bin/wl-copy",
			"xclip":   "/usr/bin/xclip",
		},
	}
	clip := &linuxClipboard{
		runner: runner,
		getenv: func(k string) string {
			if k == "WAYLAND_DISPLAY" {
				return "wayland-0"
			}
			return ""
		},
	}

	if err := clip.WriteText(context.Background(), "123456"); err != nil {
		t.Fatalf("WriteText failed: %v", err)
	}
	if runner.lastStdin != "123456" {
		t.Fatalf("lastStdin = %q, want %q", runner.lastStdin, "123456")
	}
	want := []clipboardCommand{{name: "/usr/bin/wl-copy"}}
	if !reflect.DeepEqual(runner.runCalls, want) {
		t.Fatalf("runCalls = %+v, want %+v", runner.runCalls, want)
	}
}

func TestLinuxClipboardX11SkipsWlCopyAndFallsBackToXsel(t *testing.T) {
	runner := &fakeClipboardRunner{
		available: map[string]string{
			"wl-copy": "/usr/bin/wl-copy",
			"xsel":    "/usr/bin/xsel",
		},
	}
	clip := &linuxClipboard{
		runner: runner,
		getenv: func(string) string { return "" },
	}

	if err := clip.WriteText(context.Background(), "654321"); err != nil {
		t.Fatalf("WriteText failed: %v", err)
	}
	wantLook := []string{"xclip", "xsel"}
	if !reflect.DeepEqual(runner.lookCalls, wantLook) {
		t.Fatalf("lookCalls = %v, want %v", runner.lookCalls, wantLook)
	}
	wantRun := []clipboardCommand{{name: "/usr/bin/xsel", args: []string{"--clipboard", "--input"}}}
	if !reflect.DeepEqual(runner.runCalls, wantRun) {
		t.Fatalf("runCalls = %+v, want %+v", runner.runCalls, wantRun)
	}
}

func TestLinuxClipboardUnavailableWhenNoToolInstalled(t *testing.T) {
	runner := &fakeClipboardRunner{
		available: map[string]string{
			"wl-copy": "/usr/bin/wl-copy",
		},
	}
	clip := &linuxClipboard{
		runner: runner,
		getenv: func(string) string { return "" },
	}

	err := clip.WriteText(context.Background(), "111222")
	if !errors.Is(err, ErrClipboardUnavailable) {
		t.Fatalf("expected ErrClipboardUnavailable, got %v", err)
	}
}

func TestLinuxClipboardPropagatesErrorWhenAvailableToolsFail(t *testing.T) {
	sentinel := errors.New("xclip exit 1")
	runner := &fakeClipboardRunner{
		available: map[string]string{
			"xclip": "/usr/bin/xclip",
		},
		runErrs: map[string]error{
			"/usr/bin/xclip": sentinel,
		},
	}
	clip := &linuxClipboard{
		runner: runner,
		getenv: func(string) string { return "" },
	}

	err := clip.WriteText(context.Background(), "333444")
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected %v, got %v", sentinel, err)
	}
}
