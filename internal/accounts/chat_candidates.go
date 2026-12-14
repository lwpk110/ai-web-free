package accounts

import (
	"slices"
	"time"
)

// ChatCandidate 只复制决定路由的字段，避免目录读取轮询游标、创建客户端或暴露凭据。
type ChatCandidate struct {
	ID           string
	Models       []string
	Login        bool
	Cooling      bool
	ImageCooling bool
}

func (p *Pool) ChatCandidates(types []AccountType, match func(*Account) bool) []ChatCandidate {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	var out []ChatCandidate
	for _, t := range types {
		group := p.sliceFor(t)
		if group == nil {
			continue
		}
		for _, a := range *group {
			if a.IsTemporary || (match != nil && !match(a)) || (a.Status != StatusActive && a.Status != StatusRateLimited) {
				continue
			}
			out = append(out, ChatCandidate{
				ID:           a.ID,
				Models:       slices.Clone(a.Models),
				Login:        t.Satisfies(CapFileUpload),
				Cooling:      a.IsInCooldown(now),
				ImageCooling: a.IsImageInCooldown(now),
			})
		}
	}
	return out
}
