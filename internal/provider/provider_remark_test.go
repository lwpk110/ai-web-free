package provider

import (
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/db"
)

func TestAllProviders_RemarkUpdateAndPersistence(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	// 1. GrokProvider 备注更新与 DB 重载恢复
	grok := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	if added := grok.AddAccounts([]string{"grok_user@example.com----sso=tok1; sso-rw=tok1"}, false); added != 1 {
		t.Fatalf("expected 1 grok account added, got %d", added)
	}
	grokSnaps := grok.ListAccounts("", "", "")
	if len(grokSnaps) != 1 {
		t.Fatalf("expected 1 grok snap, got %d", len(grokSnaps))
	}
	if _, err := grok.UpdateAccountRemark(grokSnaps[0].ID, "Grok 测试主号"); err != nil {
		t.Fatalf("grok UpdateAccountRemark failed: %v", err)
	}
	grokSearch := grok.ListAccounts("", "", "测试主号")
	if len(grokSearch) != 1 || grokSearch[0].Remark != "Grok 测试主号" {
		t.Fatalf("expected grok remark search match, got %+v", grokSearch)
	}
	grokReloaded := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	grokReloadedSnaps := grokReloaded.ListAccounts("", "", "")
	if len(grokReloadedSnaps) != 1 || grokReloadedSnaps[0].Remark != "Grok 测试主号" {
		t.Fatalf("expected grok remark persisted across reload, got %+v", grokReloadedSnaps)
	}

	// 2. SiliconFlowProvider 备注更新与同 Key 恢复
	sf := NewSiliconFlowProvider([]string{"sk-sf-remark-1"}, "")
	sfSnaps := sf.ListAccounts("", "", "")
	if len(sfSnaps) != 1 {
		t.Fatalf("expected 1 sf snap, got %d", len(sfSnaps))
	}
	if _, err := sf.UpdateAccountRemark(sfSnaps[0].ID, "硅基免费 Key"); err != nil {
		t.Fatalf("sf UpdateAccountRemark failed: %v", err)
	}
	sfReloaded := NewSiliconFlowProvider([]string{"sk-sf-remark-1"}, "")
	if got := sfReloaded.ListAccounts("", "", "硅基免费"); len(got) != 1 || got[0].Remark != "硅基免费 Key" {
		t.Fatalf("expected sf remark restored for same key, got %+v", got)
	}

	// 3. DashScopeProvider 备注更新与搜索
	ds := NewDashScopeProvider([]string{"dsk-remark-1#ws-1"}, "")
	dsSnaps := ds.ListAccounts("", "", "")
	if _, err := ds.UpdateAccountRemark(dsSnaps[0].ID, "百炼额度号"); err != nil {
		t.Fatalf("ds UpdateAccountRemark failed: %v", err)
	}
	if got := ds.ListAccounts("", "", "百炼额度"); len(got) != 1 || got[0].Remark != "百炼额度号" {
		t.Fatalf("expected ds remark search match, got %+v", got)
	}

	// 4. JimengProvider 备注更新与搜索
	jm := NewJimengProvider([]string{"sessionid=jm-sess-remark-1"})
	jmSnaps := jm.ListAccounts("", "", "")
	if _, err := jm.UpdateAccountRemark(jmSnaps[0].ID, "即梦积分号"); err != nil {
		t.Fatalf("jm UpdateAccountRemark failed: %v", err)
	}
	if got := jm.ListAccounts("", "", "即梦积分"); len(got) != 1 || got[0].Remark != "即梦积分号" {
		t.Fatalf("expected jm remark search match, got %+v", got)
	}
}
