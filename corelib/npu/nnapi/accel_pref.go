// corelib/npu/nnapi/accel_pref.go — the accelerator preference an app can set.
//
// The desktop turns the accelerator on with an environment variable, which
// an app cannot set for itself: `os.Getenv` reads the process environment,
// and a mobile app has no way to change it. So the app writes the
// preference into a file next to the model, and the model reads it when it
// is loaded.
//
// The file is optional: no file means the old behaviour (use the
// accelerator when the device has one). A file that cannot be read is the
// same as no file — it must never fail the load, because a failed load
// makes the app delete the model.
package nnapi

import (
	"os"
	"strings"
)

// The accelerator preferences.
const (
	// AccelAuto uses the accelerator when the device has one.
	AccelAuto = "auto"
	// AccelCPU never compiles or uses the accelerator.
	AccelCPU = "cpu"
	// AccelNPU asks for the accelerator and wants to be told when it does
	// not take effect.
	AccelNPU = "npu"
)

// AccelPrefSuffix is appended to the model path to find the preference file.
const AccelPrefSuffix = ".hwaccel"

// AccelPrefPath is the file that carries the preference for one model.
func AccelPrefPath(modelPath string) string { return modelPath + AccelPrefSuffix }

// ReadAccelPref reads the preference for a model.
//
// "" when there is no file, it cannot be read, or it says something this
// build does not know: the caller then keeps the old behaviour.
func ReadAccelPref(modelPath string) string {
	if modelPath == "" {
		return ""
	}
	b, err := os.ReadFile(AccelPrefPath(modelPath))
	if err != nil {
		return ""
	}
	switch pref := strings.ToLower(strings.TrimSpace(string(b))); pref {
	case AccelAuto, AccelCPU, AccelNPU:
		return pref
	default:
		return ""
	}
}

// AccelAllowed reports whether the accelerator may be used for this model.
//
// Only an explicit "cpu" turns it off. "npu" and "auto" both try the
// accelerator; they differ in what the app tells the user afterwards, not
// in what the engine does.
func AccelAllowed(modelPath string) bool {
	return ReadAccelPref(modelPath) != AccelCPU
}
