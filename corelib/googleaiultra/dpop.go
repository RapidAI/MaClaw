package googleaiultra

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// GenerateDPoPKey creates a new ECDSA P-256 keypair and returns its PKCS#8 PEM
// encoding for durable storage alongside the OAuth grant.
func GenerateDPoPKey() (string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", fmt.Errorf("googleaiultra: generate DPoP key: %w", err)
	}
	return EncodeDPoPKeyPEM(key)
}

// EncodeDPoPKeyPEM serializes an ECDSA P-256 private key to PKCS#8 PEM.
func EncodeDPoPKeyPEM(key *ecdsa.PrivateKey) (string, error) {
	if key == nil {
		return "", fmt.Errorf("googleaiultra: DPoP key is nil")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", fmt.Errorf("googleaiultra: marshal DPoP key: %w", err)
	}
	block := &pem.Block{Type: "PRIVATE KEY", Bytes: der}
	return string(pem.EncodeToMemory(block)), nil
}

// ParseDPoPKeyPEM decodes a PKCS#8 PEM-encoded ECDSA P-256 private key.
func ParseDPoPKeyPEM(keyPEM string) (*ecdsa.PrivateKey, error) {
	trimmed := strings.TrimSpace(keyPEM)
	if trimmed == "" {
		return nil, fmt.Errorf("googleaiultra: DPoP key PEM is empty")
	}
	block, _ := pem.Decode([]byte(trimmed))
	if block == nil {
		return nil, fmt.Errorf("googleaiultra: invalid DPoP key PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("googleaiultra: parse DPoP key: %w", err)
	}
	ecKey, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P256() {
		return nil, fmt.Errorf("googleaiultra: DPoP key must be ECDSA P-256")
	}
	return ecKey, nil
}

// publicJWK returns the RFC 7517 public JWK fields for a P-256 key. Only
// kty/crv/x/y are emitted: WebCrypto also exports ext/key_ops, which Google
// rejects in the DPoP header.
func publicJWK(pub *ecdsa.PublicKey) map[string]string {
	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	pub.X.FillBytes(xBytes)
	pub.Y.FillBytes(yBytes)
	return map[string]string{
		"kty": "EC",
		"crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(xBytes),
		"y":   base64.RawURLEncoding.EncodeToString(yBytes),
	}
}

// JWKThumbprint computes the RFC 7638 SHA-256 JWK thumbprint (base64url).
func JWKThumbprint(key *ecdsa.PrivateKey) (string, error) {
	if key == nil {
		return "", fmt.Errorf("googleaiultra: DPoP key is nil")
	}
	jwk := publicJWK(&key.PublicKey)
	// RFC 7638 requires lexicographically ordered member names.
	canonical := fmt.Sprintf(`{"crv":%q,"kty":%q,"x":%q,"y":%q}`, jwk["crv"], jwk["kty"], jwk["x"], jwk["y"])
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// NormalizeHTU strips query parameters and fragments from rawURL per RFC 9449
// section 4.2 for the DPoP proof htu claim.
func NormalizeHTU(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("googleaiultra: invalid htu URL: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("googleaiultra: htu URL missing scheme or host: %q", rawURL)
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// DPoPProofClaims are the optional claims of one DPoP proof. The zero value
// generates a fresh random jti and uses the current clock.
type DPoPProofClaims struct {
	// JTI overrides the random jti. The authorization code exchange must set
	// this to base64url(SHA-256(code)); a random jti fails and burns the
	// single-use code.
	JTI string
	// IAT overrides the proof time (unix seconds). Google sends the current
	// time in the response Date header when the local clock is ahead.
	IAT int64
	// Nonce echoes the server's DPoP-Nonce challenge.
	Nonce string
	// AccessToken, when non-empty, populates the ath claim for resource-server
	// requests (Google's token endpoint does not need ath).
	AccessToken string
}

// BuildDPoPProofWithClaims signs an RFC 9449 ES256 DPoP proof JWT with explicit
// override claims.
func BuildDPoPProofWithClaims(key *ecdsa.PrivateKey, method, rawURL string, claims DPoPProofClaims) (string, error) {
	if key == nil {
		return "", fmt.Errorf("googleaiultra: DPoP key is nil")
	}
	htu, err := NormalizeHTU(rawURL)
	if err != nil {
		return "", err
	}
	jti := strings.TrimSpace(claims.JTI)
	if jti == "" {
		jtiBytes := make([]byte, 24)
		if _, err := rand.Read(jtiBytes); err != nil {
			return "", fmt.Errorf("googleaiultra: generate jti: %w", err)
		}
		jti = base64.RawURLEncoding.EncodeToString(jtiBytes)
	}
	iat := claims.IAT
	if iat <= 0 {
		iat = time.Now().Unix()
	}
	header := map[string]any{
		"typ": "dpop+jwt",
		"alg": "ES256",
		"jwk": publicJWK(&key.PublicKey),
	}
	payloadClaims := map[string]any{
		"jti": jti,
		"htm": strings.ToUpper(strings.TrimSpace(method)),
		"htu": htu,
		"iat": iat,
	}
	if token := strings.TrimSpace(claims.AccessToken); token != "" {
		sum := sha256.Sum256([]byte(token))
		payloadClaims["ath"] = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	if nonce := strings.TrimSpace(claims.Nonce); nonce != "" {
		payloadClaims["nonce"] = nonce
	}

	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(payloadClaims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", fmt.Errorf("googleaiultra: sign DPoP proof: %w", err)
	}
	// JOSE ES256 signature is fixed 64 bytes: R || S (32 bytes each, big-endian).
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// BuildDPoPProof signs an RFC 9449 ES256 DPoP proof JWT for the given HTTP
// method and URL with a random jti and the current clock.
func BuildDPoPProof(key *ecdsa.PrivateKey, method, rawURL, accessToken, nonce string) (string, error) {
	return BuildDPoPProofWithClaims(key, method, rawURL, DPoPProofClaims{
		AccessToken: accessToken,
		Nonce:       nonce,
	})
}
