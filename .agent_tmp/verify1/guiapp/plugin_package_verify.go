package guiapp

import (
	"errors"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// These default to the skill-package helpers. Tests replace them to prove a
// missing hash, a non-ed25519 signature, or an empty fingerprint list never
// reaches them. Those helpers return nil in the cases this gate must refuse.
var (
	verifyPluginSHA256Fn    = verifyDownloadedSkillPackageSHA256
	verifyPluginSignatureFn = verifyDownloadedSkillPackageSignatureWithTrustedFingerprints
)

func pluginPackageFingerprints(cfg corelib.AppConfig) []string {
	if len(cfg.TrustedSkillPackageKeyFingerprints) == 0 {
		return nil
	}
	trusted := make([]string, 0, len(cfg.TrustedSkillPackageKeyFingerprints))
	for _, value := range cfg.TrustedSkillPackageKeyFingerprints {
		if normalized := normalizeDownloadedSkillPublicKeyFingerprint(value); normalized != "" {
			trusted = append(trusted, normalized)
		}
	}
	return trusted
}

// verifyPluginPackageIntegrity checks the zip bytes the desktop will unpack.
// An empty or non-hex hash, an empty signature, a non-ed25519 algorithm, or
// no trusted fingerprint fails before the skill helpers run.
func verifyPluginPackageIntegrity(data []byte, sum, signature string, fingerprints []string) error {
	if normalizeExpectedPackageSHA256(sum) == "" {
		return errors.New("plugin package checksum is missing")
	}
	if strings.TrimSpace(signature) == "" {
		return errors.New("plugin package signature is empty")
	}
	parsed, supported, err := parseDownloadedSkillPackageSignature(signature)
	if !supported || !strings.EqualFold(parsed.Algorithm, "ed25519") {
		return errors.New("plugin package signature algorithm is not ed25519")
	}
	if err != nil {
		return err
	}
	if len(fingerprints) == 0 {
		return errors.New("plugin package trusted fingerprints are empty")
	}
	if err := verifyPluginSHA256Fn(data, sum); err != nil {
		return err
	}
	return verifyPluginSignatureFn(data, signature, fingerprints)
}
