package spustatus

// Each profile binds one reviewed Skill to one executable target. Never
// resolve a digest by falling back to the closest installed version.
const (
	ListVersion  = "0.4.16"
	ListImage    = "sha256:5970aab28de6510f2a46490c0fdd529b7ee2540494e72e88382375852c2b6c39"
	ListSkill    = Plugin + ".spu-list-query"
	ListPrefix   = Plugin + ".product.spu.list."
	ListPrepare  = ListPrefix + "prepare"
	ListInspect  = ListPrefix + "inspect"
	ListRead     = ListPrefix + "read"
	ListRoute    = ListPrefix + "lookup"
	ListAction   = ListPrefix + "show"
	ListMax      = 10
	MaxScopeSize = 64

	// The plugin still advertises 1.0.0. Core must not mutate the already
	// published V5 status contract when the resource_version schema changes.
	StatusToolVersion = "1.0.1"
)

type Profile struct {
	Version, Skill, Path, Route, Dependency string
	Prepare, Inspect, Read                  string
	SkillSHA256, SyncSHA256, RoutingSHA256  string
	InputSHA256, RegistryChecksum           string
}

func ForSkill(skill, version string) (Profile, bool) {
	switch {
	case skill == Skill && (version == Version || version == ListVersion):
		p := Profile{
			Version: version, Skill: Skill, Path: SkillPath, Route: Route, Dependency: "spu_status",
			Prepare: Prepare, Inspect: Inspect, Read: Read, SkillSHA256: SkillSHA256, RegistryChecksum: RegistryChecksum,
			SyncSHA256:    "fa52b35b95a3b9b6dc04a8ee15b0afecc48174b2f171caf306cc2c0a09ff7efb",
			RoutingSHA256: "d10b8b4f9944b2666fb162b970cde3a495d4352ef81e7269e5e82e2141a307b0",
			InputSHA256:   "63663fd2705dc2da5613c3db3c0489c1dce618ba143c550a8546cca390547e97",
		}
		if version == ListVersion {
			p.SkillSHA256 = "594ce62a6418b2524a781cfdbf84650b5dbdd0fcbccea25fb79e08619edd9ea6"
			p.SyncSHA256 = "d90aa7fda2f78bc86b05c5b97f6ab0719fb68e974160f7ca38eea99b4fe28233"
			p.RegistryChecksum = "sha256:8ee39c6cf06333c0e2551aadc25b85b5cb69c53adcf7560dc75902fb045a0d08"
		}
		return p, true
	case skill == ListSkill && version == ListVersion:
		return Profile{
			Version: version, Skill: ListSkill, Path: "skills/spu-list-query/", Route: ListRoute, Dependency: "spu_list",
			Prepare: ListPrepare, Inspect: ListInspect, Read: ListRead,
			SkillSHA256:      "f48c94f80b8eac24647d13f7226be1e9da8bb6658ce62bb73bf01f483cf76484",
			SyncSHA256:       "efff97cfb7f6b755c6176431e58750b4bf5160bea730f12836ab736a16feb088",
			RoutingSHA256:    "cf45b37dc0894e9dbcc86c7780dd5569b53858ebfc758ba69c6728a2af4596d3",
			InputSHA256:      "1ee657331e0da3100f5e11e20f73c05837043ace00b92b2d117ea66a6c940c1a",
			RegistryChecksum: "sha256:a32b4a75f2170e434b9e83042297408c018d151155bcd958f3e6c7da32b668eb",
		}, true
	}
	return Profile{}, false
}

func ForOperation(id, version string) (Profile, bool) {
	switch id {
	case Prepare, Inspect, Read:
		return ForSkill(Skill, version)
	case ListPrepare, ListInspect, ListRead:
		return ForSkill(ListSkill, version)
	}
	return Profile{}, false
}

func IsTarget(id string) bool { return id == Read || id == ListRead }

func (p Profile) Checksum() string    { return "sha256:" + p.SkillSHA256 }
func (p Profile) RoutingPath() string { return p.Path + "locales/zh-CN/business-routing.v1.json" }
func (p Profile) SyncPath() string    { return p.Path + "locales/zh-CN/skill-sync.json" }

// Digests independently verified against 0f1d70b9 and the 0.4.16 artifact.
func (p Profile) Operations() [3]Operation {
	if p.Skill == ListSkill {
		return [3]Operation{
			{ListPrepare, "prepare", "commerce.spu_list_preparation:read", ListVersion,
				"33955261c715404efca6316f67c7b66740794b6c080f4668c4b056b39403372b",
				"1ee657331e0da3100f5e11e20f73c05837043ace00b92b2d117ea66a6c940c1a",
				"4d5aeacf77225a299db8e1808d0e9b4b170054b1e5f143ac8fb000fddd8d1fda"},
			{ListInspect, "inspect", "commerce.spu_list_inspection:read", ListVersion,
				"cd3b9977c92bf37d7b4a0a0a7df762ad17b56aa55d0a252cce4c0f4e413683e0",
				"48533dc57880d28b7eaa6f7a323ca0aaa6d9c251665f2f2d5c8f19b89d2d3e48",
				"2f326efb8a8e77007fcec8486a1e6da0cdb038c74c79ee0f56b649df082e897b"},
			{ListRead, "target", "commerce.spu_list:read", ListVersion,
				"457b802965565438c2753a49d86528665aa2834d3606a909fa74b905fc8a4490",
				"4cb2a280c1ae12b3783bdb47f2bfe960fc9b4521537f1955a7bc700586542eb4",
				"6ef03efe9edec10cb8cf6d3f77da960e0754f5f7c56a96932eb790cdb0679a70"},
		}
	}
	ops := Operations()
	if p.Version == ListVersion {
		for i := range ops {
			ops[i].Version = ListVersion
		}
		ops[1].InputHash = "8deb45e27bb5057d7b70710e8dfb27a17680d60a0109d09898628e844849b823"
		ops[2].InputHash = "a294a1480db3d31adcc53619aa1caf9cc31aec6fd8217d827e0c3a826da703c3"
	}
	return ops
}

func (o Operation) ToolVersion() string {
	if o.ID == Read && o.Version == ListVersion {
		return StatusToolVersion
	}
	return ContractVersion
}

func PackageOperations(version string) []Operation {
	p, ok := ForSkill(Skill, version)
	if !ok {
		return nil
	}
	ops := p.Operations()
	if list, ok := ForSkill(ListSkill, version); ok {
		additional := list.Operations()
		return append(ops[:], additional[:]...)
	}
	return ops[:]
}

func LookupAt(id, version string) (Operation, bool) {
	if p, ok := ForOperation(id, version); ok {
		for _, op := range p.Operations() {
			if op.ID == id {
				return op, true
			}
		}
	}
	return Operation{}, false
}
