package pyenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectFastChecksPrivatePythonUVAndVenvWithoutSubprocess(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// 1. Empty home: nothing ready.
	st := DetectFast()
	if st.Available || st.IsPrivate || st.UVAvailable || st.UVIsPrivate || st.VenvReady {
		t.Fatalf("empty home DetectFast() = %+v, want all false", st)
	}

	// 2. Zero-byte private python should not count as available.
	pyPath, err := privatePythonPath()
	if err != nil {
		t.Fatalf("privatePythonPath() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(pyPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pyPath, nil, 0755); err != nil {
		t.Fatal(err)
	}
	if st := DetectFast(); st.Available {
		t.Fatalf("zero-byte python DetectFast().Available = true, want false")
	}

	// 3. Non-empty private python -> Available && IsPrivate.
	if err := os.WriteFile(pyPath, []byte("fake-python-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	st = DetectFast()
	if !st.Available || !st.IsPrivate || st.PythonPath != pyPath {
		t.Fatalf("with python DetectFast() = %+v, want Available=true IsPrivate=true", st)
	}
	if st.UVAvailable || st.VenvReady {
		t.Fatalf("with python only DetectFast() = %+v, want UVAvailable=false VenvReady=false", st)
	}

	// 4. Add private uv -> UVAvailable && UVIsPrivate.
	uvPath, err := privateUVPath()
	if err != nil {
		t.Fatalf("privateUVPath() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(uvPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(uvPath, []byte("fake-uv-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	st = DetectFast()
	if !st.UVAvailable || !st.UVIsPrivate || st.UVPath != uvPath {
		t.Fatalf("with uv DetectFast() = %+v, want UVAvailable=true UVIsPrivate=true", st)
	}
	if st.VenvReady {
		t.Fatalf("without venv DetectFast().VenvReady = true, want false")
	}

	// 5. Add venv python without pyvenv.cfg -> still not VenvReady.
	venvDir, err := VenvDir()
	if err != nil {
		t.Fatalf("VenvDir() error = %v", err)
	}
	venvPy := venvPythonPath(venvDir)
	if err := os.MkdirAll(filepath.Dir(venvPy), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(venvPy, []byte("fake-venv-python"), 0755); err != nil {
		t.Fatal(err)
	}
	if st := DetectFast(); st.VenvReady {
		t.Fatalf("venv without pyvenv.cfg DetectFast().VenvReady = true, want false")
	}

	// 6. Add pyvenv.cfg -> VenvReady = true.
	if err := os.WriteFile(filepath.Join(venvDir, "pyvenv.cfg"), []byte("home = /fake\n"), 0644); err != nil {
		t.Fatal(err)
	}
	st = DetectFast()
	if !st.Available || !st.IsPrivate || !st.UVAvailable || !st.UVIsPrivate || !st.VenvReady || st.VenvPath != venvDir {
		t.Fatalf("complete env DetectFast() = %+v, want all true", st)
	}
}
