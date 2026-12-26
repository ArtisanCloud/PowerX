package agent

import (
	"sort"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
)

func containsModality(modalities []string, modality string) bool {
	for _, candidate := range modalities {
		if candidate == modality {
			return true
		}
	}
	return false
}

// ExcludesText rejects contradictory upstream declarations, even when a
// previously selected profile, binding or local preset happens to share the ID.
func (m OnlineCatalogModel) ExcludesText() bool {
	if len(m.ReportedModalities) > 0 {
		return !containsModality(m.ReportedModalities, "llm") && !containsModality(m.ReportedModalities, "vlm")
	}
	return m.ManualConfirmed && !containsModality(m.ManualModalities, "llm")
}

// ConfirmsText requires upstream evidence or an individual admin confirmation.
// An untyped ID can still be explicitly selected in a tenant profile or binding.
func (m OnlineCatalogModel) ConfirmsText() bool {
	return containsModality(m.ReportedModalities, "llm") ||
		m.ManualConfirmed && containsModality(m.ManualModalities, "llm")
}

// classifyOnlineModel 在同步和读取时使用同一套分类规则。
// 在线用途声明与本地可执行合同分开保存；旧版未逐条确认的未知候选必须重新审核。
func classifyOnlineModel(reg *catalog.Registry, manifest *catalog.Manifest, provider, app string, stored OnlineCatalogModel) (OnlineCatalogModel, bool) {
	entry := stored
	entry.Modalities, entry.ManualModalities = []string{}, []string{}
	entry.Match, entry.ManualConfirmed = "unmatched", false
	modalities := map[string]bool{}
	for mod := range manifest.Modalities {
		modalities[mod] = true
	}
	if group, ok := manifest.Apps[app]; ok {
		for mod := range group.Modalities {
			modalities[mod] = true
		}
	}
	for mod := range modalities {
		models, _ := reg.ModelsByApp(mod, provider, app)
		for _, local := range models {
			if local.ID == entry.ID {
				entry.Modalities = appendUnique(entry.Modalities, mod)
				entry.Match = "local"
			}
		}
	}
	if entry.Match == "unmatched" {
		for _, mod := range entry.ReportedModalities {
			if (mod == "llm" || mod == "embedding") && manifest.Drivers[mod] != "" {
				entry.Modalities = appendUnique(entry.Modalities, mod)
				entry.Match = "provider"
			}
		}
	}
	if len(entry.Modalities) == 0 && stored.ManualConfirmed {
		for _, mod := range stored.ManualModalities {
			if (mod == "llm" || mod == "embedding") && manifest.Drivers[mod] != "" && (len(entry.ReportedModalities) == 0 || containsModality(entry.ReportedModalities, mod)) {
				entry.ManualModalities = appendUnique(entry.ManualModalities, mod)
				entry.Match, entry.ManualConfirmed = "manual", true
			}
		}
	}
	corrected := false
	for _, oldMod := range stored.ManualModalities {
		if !containsModality(entry.Modalities, oldMod) && !containsModality(entry.ManualModalities, oldMod) {
			corrected = true
		}
	}
	entry.ReviewRequired = entry.Match == "unmatched" && (stored.ReviewRequired || corrected)
	sort.Strings(entry.Modalities)
	return entry, corrected
}
