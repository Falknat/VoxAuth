package macapp

import (
	"crypto/sha1"
	"crypto/sha256"
	"strings"
)

// CodeResources — печать бандла: хеши всех файлов Contents, кроме
// исполняемого (у него своя подпись), Info.plist и PkgInfo (они в слотах
// подписи). files — старые правила (SHA-1, только Resources), files2 —
// нынешние (SHA-256). Правила — те, что codesign ставит по умолчанию.

func ruleFlags(kv ...any) dict {
	d := dict{}
	for i := 0; i < len(kv); i += 2 {
		d[kv[i].(string)] = kv[i+1]
	}
	return d
}

var resourceRules = dict{
	"^Resources/":                             true,
	"^Resources/.*\\.lproj/":                  ruleFlags("optional", true, "weight", 1000),
	"^Resources/.*\\.lproj/locversion.plist$": ruleFlags("omit", true, "weight", 1100),
	"^Resources/Base\\.lproj/":                ruleFlags("weight", 1010),
	"^version.plist$":                         true,
}

var resourceRules2 = dict{
	".*\\.dSYM($|/)":      ruleFlags("weight", 11),
	"^(.*/)?\\.DS_Store$": ruleFlags("omit", true, "weight", 2000),
	"^(Frameworks|SharedFrameworks|PlugIns|Plug-ins|XPCServices|Helpers|MacOS|Library/(Automator|Spotlight|LoginItems))/": ruleFlags("nested", true, "weight", 10),
	"^.*":                    true,
	"^Info\\.plist$":         ruleFlags("omit", true, "weight", 20),
	"^PkgInfo$":              ruleFlags("omit", true, "weight", 20),
	"^Resources/":            ruleFlags("weight", 20),
	"^Resources/.*\\.lproj/": ruleFlags("optional", true, "weight", 1000),
	"^Resources/.*\\.lproj/locversion.plist$": ruleFlags("omit", true, "weight", 1100),
	"^Resources/Base\\.lproj/":                ruleFlags("weight", 1010),
	"^[^/]+$":                                 ruleFlags("nested", true, "weight", 10),
	"^embedded\\.provisionprofile$":           ruleFlags("weight", 20),
	"^version\\.plist$":                       ruleFlags("weight", 20),
}

// codeResources — печать для файлов бандла (пути от Contents/). Вложенного
// кода (MacOS/ кроме главного, Frameworks/) бандл vapp не кладёт.
func codeResources(files map[string][]byte) []byte {
	v1, v2 := dict{}, dict{}
	for name, data := range files {
		if name == "Info.plist" || name == "PkgInfo" || strings.HasPrefix(name, "MacOS/") || strings.HasPrefix(name, "_CodeSignature/") {
			continue
		}
		h1 := sha1.Sum(data)
		h2 := sha256.Sum256(data)
		if strings.HasPrefix(name, "Resources/") || name == "version.plist" {
			v1[name] = h1[:]
		}
		v2[name] = dict{"hash2": h2[:]}
	}
	return plistDoc(dict{
		"files":  v1,
		"files2": v2,
		"rules":  resourceRules,
		"rules2": resourceRules2,
	})
}
