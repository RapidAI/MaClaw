package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCMakeVerifyFixture(t *testing.T, cache string) (project, build, cmakeExe string) {
	t.Helper()
	project = t.TempDir()
	build = filepath.Join(project, "build")
	if err := os.MkdirAll(build, 0o755); err != nil {
		t.Fatal(err)
	}
	// A path with a space proves the executable is still quoted.
	cmakeDir := filepath.Join(project, "CMake Tools")
	if err := os.MkdirAll(cmakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmakeExe = filepath.Join(cmakeDir, "cmake.exe")
	if err := os.WriteFile(cmakeExe, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cache != "" {
		if err := os.WriteFile(filepath.Join(build, "CMakeCache.txt"), []byte(cache), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return project, build, cmakeExe
}

// The failing real-world tree: Visual Studio generator configured with
// Release only. A bare --build defaults to Debug and fails MSB8013.
func TestCMakeVerifyCommandPassesConfiguredConfig(t *testing.T) {
	project, _, cmakeExe := writeCMakeVerifyFixture(t, "")
	cacheValue := filepath.ToSlash(cmakeExe)
	cache := "CMAKE_GENERATOR:INTERNAL=Visual Studio 18 2026\r\n" +
		"CMAKE_CONFIGURATION_TYPES:UNINITIALIZED=Release\r\n" +
		"CMAKE_COMMAND:INTERNAL=" + cacheValue + "\r\n"
	if err := os.WriteFile(filepath.Join(project, "build", "CMakeCache.txt"), []byte(cache), 0o644); err != nil {
		t.Fatal(err)
	}
	got := selectCMakeVerifyCommand(project, hostBuildTools{})
	want := `"` + cmakeExe + `" --build build --config Release`
	if got != want {
		t.Fatalf("cmake verify command = %q, want %q", got, want)
	}
}

func TestCMakeVerifyCommandMultiConfigPreference(t *testing.T) {
	cases := []struct {
		name   string
		types  string
		expect string
	}{
		{name: "release preferred", types: "Debug;Release;MinSizeRel;RelWithDebInfo", expect: "Release"},
		{name: "debug only", types: "Debug", expect: "Debug"},
		{name: "custom only", types: "Shipping", expect: "Shipping"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := "CMAKE_GENERATOR:INTERNAL=Visual Studio 18 2026\n" +
				"CMAKE_CONFIGURATION_TYPES:STRING=" + tc.types + "\n"
			project, _, cmakeExe := writeCMakeVerifyFixture(t, cache)
			got := selectCMakeVerifyCommand(project, hostBuildTools{cmake: cmakeExe})
			want := `"` + cmakeExe + `" --build build --config ` + tc.expect
			if got != want {
				t.Fatalf("cmake verify command = %q, want %q", got, want)
			}
		})
	}
}

func TestCMakeVerifyCommandSingleConfigUnchanged(t *testing.T) {
	// Ninja (single-config) has no CMAKE_CONFIGURATION_TYPES; --config is
	// not valid there and must not be added.
	cache := "CMAKE_GENERATOR:INTERNAL=Ninja\n" +
		"CMAKE_BUILD_TYPE:STRING=Release\n"
	project, _, cmakeExe := writeCMakeVerifyFixture(t, cache)
	got := selectCMakeVerifyCommand(project, hostBuildTools{cmake: cmakeExe})
	want := `"` + cmakeExe + `" --build build`
	if got != want {
		t.Fatalf("cmake verify command = %q, want %q", got, want)
	}
	if strings.Contains(got, "--config") {
		t.Fatalf("single-config command gained --config: %q", got)
	}
}
