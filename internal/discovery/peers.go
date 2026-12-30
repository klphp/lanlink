// peers.go：设备表（发现结果的内存视图）。
//
// 只解决一个问题：同一 ID 被多次/多处上报时合并成一条，长时间没再听到就
// 标离线但不删记录。没有任何主机/主从概念 —— 每台设备对等，这里只是
// 「同一局域网里看见过谁」。
package discovery

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Peer 是同一局域网里发现到的一台设备。
type Peer struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Addr     string    `json:"addr"`
	Port     int       `json:"port"`
	PairPort int       `json:"pairPort,omitempty"` // 对方配对端口（TXT pport；0 = 用默认端口）
	LastSeen time.Time `json:"lastSeen"`
	Online   bool      `json:"online"`
}

// record 一条已从网络上收到的宣告（Transport 返回的单元，尚未校验 TXT）。
type record struct {
	Instance string
	Addr     string
	Port     int
	TXT      []string
}

// announcement 校验通过的宣告内容。
type announcement struct {
	ID       string
	Name     string
	Version  string
	Addr     string
	Port     int
	PairPort int
}

// parseTXT 从 TXT 记录里取 id / name / ver。
//
// 三个缺一不可：缺字段的条目由调用方丢弃并打 warn —— 少了 id 无法去重，
// 少了 name 无法显示，少了 ver 没法判断兼容性，任何一条都不该猜。
func parseTXT(txt []string) (announcement, error) {
	var a announcement
	kv := make(map[string]string, len(txt))
	for _, t := range txt {
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	var missing []string
	for _, k := range []string{"id", "name", "ver"} {
		if kv[k] == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return a, fmt.Errorf("TXT 缺少字段：%s", strings.Join(missing, ", "))
	}
	a.ID = kv["id"]
	a.Name = kv["name"]
	a.Version = kv["ver"]
	if v := kv["pport"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 65536 {
			a.PairPort = n
		}
	}
	return a, nil
}

// BuildTXT 生成本机广播用的 TXT 记录。
func BuildTXT(id, name, version string) []string {
	return []string{
		"id=" + id,
		"name=" + name,
		"ver=" + version,
	}
}

// registry 设备表。所有访问都在 mu 下，返回给调用方的都是拷贝 ——
// 别让外面拿着指针改字段绕开锁。
type registry struct {
	mu       sync.Mutex
	peers    map[string]*Peer
	offAfter time.Duration
}

func newRegistry(offAfter time.Duration) *registry {
	return &registry{peers: map[string]*Peer{}, offAfter: offAfter}
}

// observe 记一条宣告。同一 ID 只留一条（合并地址/端口/名字），返回是否
// 有「值得通知订阅者」的变化 —— 只是 LastSeen 刷新不算变化，否则每轮
// 查询都会刷一遍事件。
func (r *registry) observe(a announcement, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	old, exists := r.peers[a.ID]
	if !exists {
		r.peers[a.ID] = &Peer{
			ID:       a.ID,
			Name:     a.Name,
			Addr:     a.Addr,
			Port:     a.Port,
			PairPort: a.PairPort,
			LastSeen: now,
			Online:   true,
		}
		return true
	}

	changed := !old.Online || old.Name != a.Name || old.Addr != a.Addr || old.Port != a.Port || old.PairPort != a.PairPort
	old.Name = a.Name
	if a.Addr != "" {
		old.Addr = a.Addr
	}
	if a.Port != 0 {
		old.Port = a.Port
	}
	if a.PairPort != 0 {
		old.PairPort = a.PairPort
	}
	if now.After(old.LastSeen) {
		old.LastSeen = now
	}
	old.Online = true
	return changed
}

// sweep 把超过 offAfter 没再听到的设备标为离线（记录不删，重见即回来）。
func (r *registry) sweep(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	changed := false
	for _, p := range r.peers {
		online := now.Sub(p.LastSeen) <= r.offAfter
		if p.Online != online {
			p.Online = online
			changed = true
		}
	}
	return changed
}

// list 返回设备表拷贝，按名称（同名按 ID）排序，顺序稳定方便 UI 与断言。
// Online 以传入的 now 现算，不依赖上一轮 sweep 有没有跑到。
func (r *registry) list(now time.Time) []Peer {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]Peer, 0, len(r.peers))
	for _, p := range r.peers {
		cp := *p
		cp.Online = now.Sub(cp.LastSeen) <= r.offAfter
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// get 按 ID 取一台（拷贝）。
func (r *registry) get(id string, now time.Time) (Peer, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.peers[id]
	if !ok {
		return Peer{}, false
	}
	cp := *p
	cp.Online = now.Sub(cp.LastSeen) <= r.offAfter
	return cp, true
}
