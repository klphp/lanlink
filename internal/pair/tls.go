package pair

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// ErrNotPaired 对端公钥不在配对记录里：握手拒绝，连接断开。
// 用 errors.Is 判断；错误文本带对方公钥指纹，日志里能直接看出是谁被拒。
var ErrNotPaired = errors.New("err.pair.notPaired")

// ErrPeerKeyMismatch 客户端发现服务端证书公钥与配对记录不一致。
var ErrPeerKeyMismatch = errors.New("err.pair.peerKeyMismatch")

// Fingerprint 公钥指纹：对 Ed25519 公钥原始字节做 SHA-256 后取十六进制全串。
// 证书是自签的，不靠 CA 链，靠这个指纹把「证书里的公钥」与配对记录对上。
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

// selfSignedCert 用本机身份生成自签证书（只活在内存里，不落盘）：
// 私钥就是 identity.json 里那把 Ed25519 密钥，证书只是 TLS 的载体，
// 信任判定不看证书签发者，只看公钥是否在 peers.json 里。
func selfSignedCert(ident *Identity, now time.Time) (tls.Certificate, error) {
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("生成证书序列号失败：%w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: ident.ID},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, ident.PublicKey, ident.PrivateKey)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("生成自签证书失败：%w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: ident.PrivateKey}, nil
}

// leafKey 从 TLS 传来的原始证书里取出 Ed25519 公钥。
func leafKey(rawCerts [][]byte) (ed25519.PublicKey, error) {
	if len(rawCerts) == 0 {
		return nil, errors.New("对端未出示证书")
	}
	cert, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return nil, fmt.Errorf("解析对端证书失败：%w", err)
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("对端证书公钥不是 Ed25519（%T）", cert.PublicKey)
	}
	return pub, nil
}

// serverTLSConfig 服务端配置：必须出示客户端证书，且公钥必须在配对记录里。
//
// 关闭会话票据（SessionTicketsDisabled）：会话恢复时 Go 不会调用
// VerifyPeerCertificate —— 开着的话，一台曾经配对、后来被 Remove 的设备
// 可以拿旧会话直接恢复连接，绕过「只认配对表」的规则。
func serverTLSConfig(ident *Identity, peers *Peers) (*tls.Config, error) {
	cert, err := selfSignedCert(ident, time.Now())
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates:           []tls.Certificate{cert},
		ClientAuth:             tls.RequireAnyClientCert,
		MinVersion:             tls.VersionTLS13,
		SessionTicketsDisabled: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			pub, err := leafKey(rawCerts)
			if err != nil {
				return fmt.Errorf("%w：%v", ErrNotPaired, err)
			}
			if _, ok := peers.FindByKey(pub); !ok {
				return fmt.Errorf("%w：公钥指纹 %s", ErrNotPaired, Fingerprint(pub))
			}
			return nil
		},
	}, nil
}

// clientTLSConfig 客户端配置：证书是自签的，跳过了系统 CA 校验（InsecureSkipVerify），
// 改由 VerifyPeerCertificate 核对服务端证书公钥必须等于配对记录里的 pubKey。
// 同样禁用会话票据，理由同服务端。
func clientTLSConfig(ident *Identity, peer Peer) (*tls.Config, error) {
	cert, err := selfSignedCert(ident, time.Now())
	if err != nil {
		return nil, err
	}
	want, err := peer.Key()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates:           []tls.Certificate{cert},
		InsecureSkipVerify:     true, // 自签证书，不走系统 CA；下面按配对公钥校验
		MinVersion:             tls.VersionTLS13,
		SessionTicketsDisabled: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			got, err := leafKey(rawCerts)
			if err != nil {
				return fmt.Errorf("%w：%v", ErrPeerKeyMismatch, err)
			}
			if !got.Equal(want) {
				return fmt.Errorf("%w：对方公钥指纹 %s 与配对记录 %s 不一致",
					ErrPeerKeyMismatch, Fingerprint(got), Fingerprint(want))
			}
			return nil
		},
	}, nil
}
