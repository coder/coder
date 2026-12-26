package gitsshkey_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/coder/coder/v2/coderd/gitsshkey"
	"github.com/coder/coder/v2/cryptorand"
)

func TestGitSSHKeys(t *testing.T) {
	t.Parallel()

	verifyKeyPair := func(t *testing.T, private, public string) {
		signer, err := ssh.ParsePrivateKey([]byte(private))
		require.NoError(t, err)
		p, err := ssh.ParsePublicKey(signer.PublicKey().Marshal())
		require.NoError(t, err)
		publicKey := string(ssh.MarshalAuthorizedKey(p))
		require.Equal(t, publicKey, public)
	}

	// The key type is part of the contract: users register the public key
	// with Git providers that may restrict which types they accept.
	for _, tc := range []struct {
		algorithm gitsshkey.Algorithm
		keyType   string
	}{
		{gitsshkey.AlgorithmEd25519, ssh.KeyAlgoED25519},
		{gitsshkey.AlgorithmECDSA, ssh.KeyAlgoECDSA256},
		{gitsshkey.AlgorithmECDSAP384, ssh.KeyAlgoECDSA384},
		{gitsshkey.AlgorithmECDSAP521, ssh.KeyAlgoECDSA521},
		{gitsshkey.AlgorithmRSA4096, ssh.KeyAlgoRSA},
	} {
		t.Run(string(tc.algorithm), func(t *testing.T) {
			t.Parallel()
			pv, pb, err := gitsshkey.Generate(tc.algorithm)
			require.NoError(t, err)
			verifyKeyPair(t, pv, pb)

			// The authorized key format starts with the key type.
			require.Equal(t, tc.keyType, strings.Fields(pb)[0])
		})
	}
	t.Run("ParseAlgorithm", func(t *testing.T) {
		t.Parallel()
		for _, algorithm := range gitsshkey.Algorithms() {
			parsed, err := gitsshkey.ParseAlgorithm(strings.ToUpper(string(algorithm)))
			require.NoError(t, err)
			require.Equal(t, algorithm, parsed)
		}
		r, _ := cryptorand.String(6)
		_, err := gitsshkey.ParseAlgorithm(r)
		require.Error(t, err, "random string should fail")
		_, err = gitsshkey.ParseAlgorithm("")
		require.Error(t, err, "empty string should fail")
	})
}

func BenchmarkGenerate(b *testing.B) {
	for i := 0; i < b.N; i++ {
		// Note that this is using dumbRand under the hood, so it will be
		// a lot slower in production.
		_, _, err := gitsshkey.Generate(gitsshkey.AlgorithmRSA4096)
		if err != nil {
			b.Fatal(err)
		}
	}
}
