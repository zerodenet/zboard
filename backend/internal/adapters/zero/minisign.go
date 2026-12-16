package zero

import (
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/blake2b"
)

const (
	minisignAlgLegacy    = "Ed" // Raw Ed25519 signature over message
	minisignAlgPrehashed = "ED" // Ed25519 signature over BLAKE2b-512(message)

	minisignPubKeyDecodedLen = 2 + 8 + ed25519.PublicKeySize // 42 bytes
	minisignSigDecodedLen    = 2 + 8 + ed25519.SignatureSize // 74 bytes
)

// MinisignPublicKey represents a parsed Minisign Ed25519 release public key.
type MinisignPublicKey struct {
	KeyID  [8]byte
	PubKey ed25519.PublicKey
}

// MinisignSignature represents a parsed 4-line Minisign signature file (.minisig).
type MinisignSignature struct {
	Algorithm        string
	KeyID            [8]byte
	Signature        []byte
	UntrustedComment string
	TrustedComment   string
	GlobalSignature  []byte
}

// ParseMinisignPublicKey parses either a single-line base64 Minisign public key
// (`RW...`) or a standard two-line `.pub` file (`untrusted comment: ...\nRW...`).
func ParseMinisignPublicKey(raw string) (MinisignPublicKey, error) {
	lines := nonEmptyTrimmedLines(raw)
	if len(lines) == 0 {
		return MinisignPublicKey{}, errors.New("minisign public key is empty")
	}
	encoded := lines[0]
	if strings.HasPrefix(strings.ToLower(encoded), "untrusted comment:") {
		if len(lines) < 2 {
			return MinisignPublicKey{}, errors.New("minisign public key file missing key line")
		}
		encoded = lines[1]
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return MinisignPublicKey{}, fmt.Errorf("decode minisign public key: %w", err)
	}
	if len(decoded) != minisignPubKeyDecodedLen {
		return MinisignPublicKey{}, fmt.Errorf("invalid minisign public key length %d", len(decoded))
	}
	if string(decoded[:2]) != minisignAlgLegacy {
		return MinisignPublicKey{}, fmt.Errorf("unsupported minisign public key algorithm %q", string(decoded[:2]))
	}
	var out MinisignPublicKey
	copy(out.KeyID[:], decoded[2:10])
	out.PubKey = make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(out.PubKey, decoded[10:])
	return out, nil
}

// ParseMinisignSignature parses a standard 4-line Minisign `.minisig` signature.
func ParseMinisignSignature(raw []byte) (MinisignSignature, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	rawLines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(rawLines) != 4 {
		return MinisignSignature{}, fmt.Errorf("minisign signature must have exactly 4 lines, got %d", len(rawLines))
	}
	if !strings.HasPrefix(rawLines[0], "untrusted comment: ") {
		return MinisignSignature{}, errors.New("minisign signature missing untrusted comment header")
	}
	if !strings.HasPrefix(rawLines[2], "trusted comment: ") {
		return MinisignSignature{}, errors.New("minisign signature missing trusted comment header")
	}

	sigBin, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawLines[1]))
	if err != nil {
		return MinisignSignature{}, fmt.Errorf("decode minisign signature block: %w", err)
	}
	if len(sigBin) != minisignSigDecodedLen {
		return MinisignSignature{}, fmt.Errorf("invalid minisign signature block length %d", len(sigBin))
	}
	alg := string(sigBin[:2])
	if alg != minisignAlgLegacy && alg != minisignAlgPrehashed {
		return MinisignSignature{}, fmt.Errorf("unsupported minisign signature algorithm %q", alg)
	}

	globalSig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawLines[3]))
	if err != nil {
		return MinisignSignature{}, fmt.Errorf("decode minisign global signature: %w", err)
	}
	if len(globalSig) != ed25519.SignatureSize {
		return MinisignSignature{}, fmt.Errorf("invalid minisign global signature length %d", len(globalSig))
	}

	var out MinisignSignature
	out.Algorithm = alg
	copy(out.KeyID[:], sigBin[2:10])
	out.Signature = append([]byte(nil), sigBin[10:]...)
	out.UntrustedComment = strings.TrimPrefix(rawLines[0], "untrusted comment: ")
	out.TrustedComment = strings.TrimPrefix(rawLines[2], "trusted comment: ")
	out.GlobalSignature = globalSig
	return out, nil
}

// VerifyMinisign verifies a Minisign `.minisig` signature over raw message bytes
// using an independently pinned trusted public key.
func VerifyMinisign(pubKeyText string, message, rawSignature []byte) (MinisignSignature, error) {
	pub, err := ParseMinisignPublicKey(pubKeyText)
	if err != nil {
		return MinisignSignature{}, err
	}
	sig, err := ParseMinisignSignature(rawSignature)
	if err != nil {
		return MinisignSignature{}, err
	}
	if subtle.ConstantTimeCompare(pub.KeyID[:], sig.KeyID[:]) != 1 {
		return MinisignSignature{}, errors.New("minisign signature key ID does not match trusted release public key")
	}

	var dataToVerify []byte
	switch sig.Algorithm {
	case minisignAlgPrehashed:
		sum := blake2b.Sum512(message)
		dataToVerify = sum[:]
	case minisignAlgLegacy:
		dataToVerify = message
	default:
		return MinisignSignature{}, fmt.Errorf("unsupported minisign algorithm %q", sig.Algorithm)
	}

	if !ed25519.Verify(pub.PubKey, dataToVerify, sig.Signature) {
		return MinisignSignature{}, errors.New("minisign payload signature verification failed")
	}

	globalPayload := make([]byte, 0, len(sig.Signature)+len(sig.TrustedComment))
	globalPayload = append(globalPayload, sig.Signature...)
	globalPayload = append(globalPayload, []byte(sig.TrustedComment)...)
	if !ed25519.Verify(pub.PubKey, globalPayload, sig.GlobalSignature) {
		return MinisignSignature{}, errors.New("minisign trusted comment global signature verification failed")
	}
	return sig, nil
}

// SignMinisignPrehashed produces a standard prehashed (`ED` / BLAKE2b-512)
// Minisign public key string and `.minisig` signature bytes for isolated tests.
func SignMinisignPrehashed(priv ed25519.PrivateKey, keyID [8]byte, message []byte, untrustedComment, trustedComment string) (string, []byte) {
	pub := priv.Public().(ed25519.PublicKey)
	pubRaw := make([]byte, 0, minisignPubKeyDecodedLen)
	pubRaw = append(pubRaw, []byte(minisignAlgLegacy)...)
	pubRaw = append(pubRaw, keyID[:]...)
	pubRaw = append(pubRaw, pub...)
	pubEncoded := base64.StdEncoding.EncodeToString(pubRaw)

	sum := blake2b.Sum512(message)
	msgSig := ed25519.Sign(priv, sum[:])

	sigBlock := make([]byte, 0, minisignSigDecodedLen)
	sigBlock = append(sigBlock, []byte(minisignAlgPrehashed)...)
	sigBlock = append(sigBlock, keyID[:]...)
	sigBlock = append(sigBlock, msgSig...)

	globalPayload := make([]byte, 0, len(msgSig)+len(trustedComment))
	globalPayload = append(globalPayload, msgSig...)
	globalPayload = append(globalPayload, []byte(trustedComment)...)
	globalSig := ed25519.Sign(priv, globalPayload)

	if untrustedComment == "" {
		untrustedComment = "signature from minisign secret key"
	}
	sigText := fmt.Sprintf("untrusted comment: %s\n%s\ntrusted comment: %s\n%s\n",
		untrustedComment,
		base64.StdEncoding.EncodeToString(sigBlock),
		trustedComment,
		base64.StdEncoding.EncodeToString(globalSig),
	)
	return pubEncoded, []byte(sigText)
}

func nonEmptyTrimmedLines(raw string) []string {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
