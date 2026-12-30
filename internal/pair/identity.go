// Package pair 设备配对与可信通道：本机 Ed25519 身份、配对记录（peers.json）、
// 自签证书的 TLS 服务端与客户端，以及一条 ping 请求。
//
// 设计口径：
//   - 没有主机、没有主从、没有选举：每台设备都是对等节点；
//   - 设备 ID 沿用 internal/discovery 的 device-id 文件，全应用只有一个 ID；
//   - 证书自签（不设 CA），信任来自 peers.json：对端证书公钥必须与配对记录一致；
//   - 未配对设备的 TLS 握手直接失败，服务端留下点名原因（含公钥指纹）的 warn。
//
// 落盘与 internal/settings 同一套：目录 0700、文件 0600、tmp → fsync → rename
// 原子写；文件损坏时报错、不覆盖原文件。
package pair

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/discovery"
)

const (
	appDir       = "lanlink"
	identityFile = "identity.json"
	dirPerm      = 0o700
	filePerm     = 0o600
	tmpSuffix    = ".tmp"
)

// Identity 本机长期身份：设备 ID + Ed25519 密钥对。
// 私钥只以 0600 存在本机配置目录，不出网；对外只暴露公钥与指纹。
type Identity struct {
	ID         string             `json:"id"`
	PublicKey  ed25519.PublicKey  `json:"publicKey"`
	PrivateKey ed25519.PrivateKey `json:"privateKey"`
	CreatedAt  time.Time          `json:"createdAt"`
}

// resolveDir 配置目录：留空用 os.UserConfigDir()/lanlink。
func resolveDir(dir string) (string, error) {
	if strings.TrimSpace(dir) != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("拿不到用户配置目录：%w", err)
	}
	return filepath.Join(base, appDir), nil
}

// LoadOrCreateIdentity 读取本机身份；identity.json 不存在时生成 Ed25519
// 密钥对并原子写盘（目录 0700、文件 0600）。
//
// 设备 ID 复用 discovery 的 device-id 文件，不另起一个 ID：同一台机器在
// 发现表与配对表里必须是同一个标识。
//
// 文件存在但内容损坏（不是 JSON、字段缺失、密钥长度不对、公私钥不匹配、
// ID 与 device-id 不一致）一律报错且不覆盖原文件：悄悄换身份等于让对方
// 眼里的「同一台设备」变成另一台。
func LoadOrCreateIdentity(dir string) (*Identity, error) {
	dir, err := resolveDir(dir)
	if err != nil {
		return nil, err
	}
	id, err := discovery.LoadOrCreateDeviceID(dir)
	if err != nil {
		return nil, fmt.Errorf("读取设备 ID 失败：%w", err)
	}

	path := filepath.Join(dir, identityFile)
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		return decodeIdentity(path, raw, id)
	case errors.Is(err, os.ErrNotExist):
		// 首次启动：生成并写入
	default:
		return nil, fmt.Errorf("读取身份文件失败（%s）：%w", path, err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成 Ed25519 密钥对失败：%w", err)
	}
	ident := &Identity{
		ID:         id,
		PublicKey:  pub,
		PrivateKey: priv,
		CreatedAt:  time.Now().UTC(),
	}
	raw, err = json.MarshalIndent(ident, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化身份文件失败：%w", err)
	}
	raw = append(raw, '\n')

	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("创建配置目录失败：%w", err)
	}
	if err := os.Chmod(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("配置目录权限收紧失败：%w", err)
	}
	if err := writeFileAtomic(path, raw); err != nil {
		return nil, fmt.Errorf("写入身份文件失败：%w", err)
	}
	return ident, nil
}

// decodeIdentity 解析并校验已有身份文件。任何不一致都点名原因返回错误。
func decodeIdentity(path string, raw []byte, wantID string) (*Identity, error) {
	var ident Identity
	if err := json.Unmarshal(raw, &ident); err != nil {
		return nil, fmt.Errorf("身份文件损坏（%s）：%v", path, err)
	}
	switch {
	case ident.ID == "":
		return nil, fmt.Errorf("身份文件损坏（%s）：缺少 id", path)
	case ident.ID != wantID:
		return nil, fmt.Errorf("身份文件损坏（%s）：id 与设备 ID 文件不一致", path)
	case len(ident.PrivateKey) != ed25519.PrivateKeySize:
		return nil, fmt.Errorf("身份文件损坏（%s）：privateKey 长度不对（%d 字节）", path, len(ident.PrivateKey))
	case len(ident.PublicKey) != ed25519.PublicKeySize:
		return nil, fmt.Errorf("身份文件损坏（%s）：publicKey 长度不对（%d 字节）", path, len(ident.PublicKey))
	}
	if !bytes.Equal(ident.PrivateKey.Public().(ed25519.PublicKey), ident.PublicKey) {
		return nil, fmt.Errorf("身份文件损坏（%s）：公钥与私钥不匹配", path)
	}
	return &ident, nil
}

// writeFileAtomic 同目录写 tmp → fsync → close → chmod → rename。
// 与 internal/settings 的落盘做法一致：rename 在同一文件系统内是原子的，
// 进程中途被杀也不会留下半截 JSON。任何一步失败都删掉 tmp，不留残留。
func writeFileAtomic(path string, raw []byte) error {
	tmp := path + tmpSuffix
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, filePerm)
	if err != nil {
		return fmt.Errorf("创建临时文件失败：%w", err)
	}
	fail := func(step string, cause error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("%s失败：%w", step, cause)
	}
	if _, err := f.Write(raw); err != nil {
		return fail("写临时文件", err)
	}
	if err := f.Sync(); err != nil {
		return fail("临时文件落盘", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("关闭临时文件失败：%w", err)
	}
	if err := os.Chmod(tmp, filePerm); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("临时文件权限设置失败：%w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("替换文件失败：%w", err)
	}
	// 目录 fsync 把 rename 本身落盘。个别文件系统不支持目录 fsync，
	// 失败不影响已成功的 rename，故不当作错误。
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
