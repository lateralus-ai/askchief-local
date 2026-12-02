package update

// releasePublicKey is the release-signing key's public half: base64 of the
// 32-byte ed25519 key whose seed is the release workflow's secret
// BRIDGE_RELEASE_SIGNING_KEY. Bridges update themselves only to releases
// whose SHA256SUMS it verifies. Empty: this build never updates itself.
//
// It is in the source, not a build setting, so anyone can check which key a
// release trusts. (The update tests build with a throwaway one:
// -ldflags "-X github.com/lateralus-ai/askchief-local/internal/update.releasePublicKey=...".)
var releasePublicKey = "Wz/O1hicG9vbYxWz9UsJcfTGOGyU3lu8HPYMTU8oWW0="
