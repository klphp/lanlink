package pair

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	peersFile = "peers.json"
	bakSuffix = ".bak"
)

// Peer 一条配对记录。
type Peer struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	PubKey   string    `json:"pubKey"` // Ed25519 公钥，base64 标准编码
	Addr     string    `json:"addr"`
	PairedAt time.Time `json:"pairedAt"`
	// Source 这条记录怎么来的：manual（配对码）或 auto（自动信任）；旧文件没有该字段，读出为空按 manual 算。
	Source string `json:"source,omitempty"`
	// PairPort 对方配对端口的实际监听端口（配对/自动信任时对端告诉我们的）。
	// 旧文件没有该字段，读出为 0 按「不知道」处理（存活探测据此不猜默认端口）。
	PairPort int `json:"pairPort,omitempty"`
}

// Key 解出配对记录里的公钥字节。
func (p Peer) Key() (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(p.PubKey))
	if err != nil {
		return nil, fmt.Errorf("配对记录 %s 的 pubKey 不是合法 base64：%w", p.ID, err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("配对记录 %s 的 pubKey 长度不对（%d 字节，应为 %d）", p.ID, len(b), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(b), nil
}

// peersDoc peers.json 的磁盘结构。
type peersDoc struct {
	Peers []Peer `json:"peers"`
}

// Peers 配对记录存储：单写者、互斥锁，读写都在锁内，对外只返回拷贝。
// 每次 Add/Remove 都原子写盘（覆盖前留一份 .bak），写盘成功后才更新内存。
type Peers struct {
	mu      sync.Mutex
	path    string
	m       map[string]Peer
	corrupt error // 非空表示磁盘文件已损坏：拒绝一切写入，避免覆盖用户文件
}

// OpenPeers 读取 peers.json。文件不存在 = 还没配过对：空表、不报错、不写盘。
// 文件存在但损坏时返回错误且不覆盖原文件；返回的 *Peers 仍可查询，写入会被拒绝。
func OpenPeers(dir string) (*Peers, error) {
	dir, err := resolveDir(dir)
	if err != nil {
		return nil, err
	}
	p := &Peers{path: filepath.Join(dir, peersFile), m: map[string]Peer{}}

	raw, err := os.ReadFile(p.path)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		return p, nil
	default:
		p.corrupt = fmt.Errorf("读取配对记录失败（%s）：%w", p.path, err)
		return p, p.corrupt
	}

	var doc peersDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		p.corrupt = fmt.Errorf("配对记录损坏（%s）：%v", p.path, err)
		return p, p.corrupt
	}
	for _, peer := range doc.Peers {
		if strings.TrimSpace(peer.ID) == "" {
			p.corrupt = fmt.Errorf("配对记录损坏（%s）：有一条缺少 id", p.path)
			return p, p.corrupt
		}
		if _, err := peer.Key(); err != nil {
			p.corrupt = fmt.Errorf("配对记录损坏（%s）：%v", p.path, err)
			return p, p.corrupt
		}
		p.m[peer.ID] = peer
	}
	return p, nil
}

// Path 配对记录文件路径。
func (p *Peers) Path() string { return p.path }

// List 列出全部配对设备（按名称、再按 ID 排序，顺序稳定）。
func (p *Peers) List() []Peer {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Peer, 0, len(p.m))
	for _, v := range p.m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// IsPaired 该设备 ID 是否在配对记录里。
func (p *Peers) IsPaired(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.m[id]
	return ok
}

// Get 取一条配对记录（拷贝）。
func (p *Peers) Get(id string) (Peer, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.m[id]
	return v, ok
}

// FindByKey 按公钥查配对记录。服务端握手校验用它：只认配对表里出现过的公钥。
func (p *Peers) FindByKey(key ed25519.PublicKey) (Peer, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, v := range p.m {
		k, err := v.Key()
		if err != nil {
			continue
		}
		if k.Equal(key) {
			return v, true
		}
	}
	return Peer{}, false
}

// Add 新增或更新一条配对记录。写盘成功后才更新内存。
func (p *Peers) Add(peer Peer) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.corrupt != nil {
		return fmt.Errorf("配对记录文件已损坏，拒绝写入（原文件保持原样）：%w", p.corrupt)
	}
	if strings.TrimSpace(peer.ID) == "" {
		return errors.New("配对记录缺少 id")
	}
	if _, err := peer.Key(); err != nil {
		return err
	}
	if peer.PairedAt.IsZero() {
		peer.PairedAt = time.Now().UTC()
	}
	next := p.cloneLocked()
	next[peer.ID] = peer
	return p.writeLocked(next)
}

// SourceManual / SourceAuto 配对记录来源（写进 peers.json 的 source 字段，旧文件没有该字段按 manual 读）。
const (
	SourceManual = "manual"
	SourceAuto   = "auto"
)

// Trust 自动信任（TOFU）写入：该 ID 没有记录时直接新增（source=auto）；
// 已有记录且公钥相同 → 只更新名称/地址（不动 PairedAt），返回 added=false；
// 已有记录但公钥不同 → 拒绝并返回 ErrKeyChanged，不覆盖原记录。
func (p *Peers) Trust(peer Peer) (added bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.corrupt != nil {
		return false, fmt.Errorf("配对记录文件已损坏，拒绝写入（原文件保持原样）：%w", p.corrupt)
	}
	if strings.TrimSpace(peer.ID) == "" {
		return false, errors.New("配对记录缺少 id")
	}
	key, err := peer.Key()
	if err != nil {
		return false, err
	}
	next := p.cloneLocked()
	if old, ok := p.m[peer.ID]; ok {
		oldKey, kerr := old.Key()
		if kerr != nil || !oldKey.Equal(key) {
			return false, fmt.Errorf("%w：设备 %s 报上来的公钥与已信任记录不一致", ErrKeyChanged, peer.ID)
		}
		if peer.Name == "" {
			peer.Name = old.Name
		}
		if peer.Addr == "" {
			peer.Addr = old.Addr
		}
		// 自动信任刷新不带配对端口（0）时保留上次记下的值，别把端口抹掉。
		if peer.PairPort <= 0 {
			peer.PairPort = old.PairPort
		}
		peer.PairedAt = old.PairedAt
		if peer.Source == "" {
			peer.Source = old.Source
		}
		if peer == old {
			return false, nil
		}
		next[peer.ID] = peer
		return false, p.writeLocked(next)
	}
	if peer.PairedAt.IsZero() {
		peer.PairedAt = time.Now().UTC()
	}
	if peer.Source == "" {
		peer.Source = SourceAuto
	}
	next[peer.ID] = peer
	if err := p.writeLocked(next); err != nil {
		return false, err
	}
	return true, nil
}

// Remove 删除一条配对记录（不存在不算错）。
func (p *Peers) Remove(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.corrupt != nil {
		return fmt.Errorf("配对记录文件已损坏，拒绝写入（原文件保持原样）：%w", p.corrupt)
	}
	if _, ok := p.m[id]; !ok {
		return nil
	}
	next := p.cloneLocked()
	delete(next, id)
	return p.writeLocked(next)
}

func (p *Peers) cloneLocked() map[string]Peer {
	out := make(map[string]Peer, len(p.m))
	for k, v := range p.m {
		out[k] = v
	}
	return out
}

// writeLocked 原子写盘并更新内存。调用方须持锁（单写者）。
func (p *Peers) writeLocked(next map[string]Peer) error {
	raw, err := encodePeers(next)
	if err != nil {
		return err
	}
	dir := filepath.Dir(p.path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("创建配置目录失败：%w", err)
	}
	if err := os.Chmod(dir, dirPerm); err != nil {
		return fmt.Errorf("配置目录权限收紧失败：%w", err)
	}
	// 覆盖前把旧文件留成 .bak（首次写入没有旧文件，不留）。
	if old, err := os.ReadFile(p.path); err == nil {
		bak := p.path + bakSuffix
		if err := os.WriteFile(bak, old, filePerm); err != nil {
			return fmt.Errorf("写备份文件失败（未写入）：%w", err)
		}
		if err := os.Chmod(bak, filePerm); err != nil {
			return fmt.Errorf("备份文件权限收紧失败（未写入）：%w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取旧配对记录失败（未写入）：%w", err)
	}
	if err := writeFileAtomic(p.path, raw); err != nil {
		return err
	}
	p.m = next
	return nil
}

// encodePeers 序列化配对记录（按 ID 排序，输出稳定）。
func encodePeers(m map[string]Peer) ([]byte, error) {
	doc := peersDoc{Peers: make([]Peer, 0, len(m))}
	for _, v := range m {
		doc.Peers = append(doc.Peers, v)
	}
	sort.Slice(doc.Peers, func(i, j int) bool { return doc.Peers[i].ID < doc.Peers[j].ID })
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化配对记录失败：%w", err)
	}
	return append(raw, '\n'), nil
}
