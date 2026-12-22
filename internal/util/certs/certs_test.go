package util

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

// CAs from cert-manager or openssl often have an EC or a PKCS #8 key.
func TestGenerateSecret_CAKeyFormats(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "own-ca"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	sec1, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	for blockType, keyDER := range map[string][]byte{"EC PRIVATE KEY": sec1, "PRIVATE KEY": pkcs8} {
		ca := &corev1.Secret{Data: map[string][]byte{
			"tls.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			"tls.key": pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: keyDER}),
		}}
		s, err := GenerateSecret("server", "server", "a.example.com", 0, ca)
		require.NoError(t, err, blockType)
		cert, err := DecodeCertificate(s.Data["tls.crt"])
		require.NoError(t, err)
		require.NoError(t, cert.CheckSignatureFrom(caCert))
	}
}

func TestGenerateSecret_UnusableCA(t *testing.T) {
	for name, data := range map[string]map[string][]byte{
		"no data": nil,
		"not PEM": {"tls.crt": []byte("x"), "tls.key": []byte("y")},
	} {
		_, err := GenerateSecret("server", "server", "a.example.com", 0, &corev1.Secret{Data: data})
		require.Error(t, err, name)
	}
}
