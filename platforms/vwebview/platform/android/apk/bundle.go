package apk

import (
	"path"
	"sort"
	"strings"
)

// bundle собирает подписанный Android App Bundle из тех же данных, что и APK.
func bundle(pkg string, manifest *Node, types []ResType, files []Entry, xmlProto map[string][]byte, signer *Signer, libs bool) ([]byte, error) {
	var parts []Entry
	parts = append(parts, Entry{Name: "BundleConfig.pb", Data: bundleConfig(libs)})
	parts = append(parts, Entry{Name: "base/manifest/AndroidManifest.xml", Data: protoXML(manifest)})
	parts = append(parts, Entry{Name: "base/resources.pb", Data: resourceTableNamed(pkg, types)})
	for _, f := range files {
		name, data, ok := bundlePath(f, xmlProto)
		if !ok {
			continue
		}
		parts = append(parts, Entry{Name: name, Data: data})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].Name < parts[j].Name })
	signed, err := jarSign(parts, signer)
	if err != nil {
		return nil, err
	}
	parts = append(signed, parts...)
	return zipStore(parts), nil
}

func bundlePath(f Entry, xmlProto map[string][]byte) (string, []byte, bool) {
	n := f.Name
	switch {
	case n == "AndroidManifest.xml" || n == "resources.arsc" || strings.HasPrefix(n, "META-INF/"):
		return "", nil, false
	case n == "classes.dex" || strings.HasPrefix(n, "classes") && strings.HasSuffix(n, ".dex"):
		return "base/dex/" + path.Base(n), f.Data, true
	case strings.HasPrefix(n, "res/"):
		data := f.Data
		if p, ok := xmlProto[n]; ok {
			data = p
		}
		return "base/" + n, data, true
	case strings.HasPrefix(n, "assets/"):
		return "base/" + n, f.Data, true
	case strings.HasPrefix(n, "lib/"):
		return "base/" + n, f.Data, true
	default:
		return "base/root/" + n, f.Data, true
	}
}

func bundleConfig(libs bool) []byte {
	globs := []string{"**.3g2", "**.3gp", "**.png", "**.jpg", "**.jpeg", "**.webp", "**.gif", "**.wav", "**.mp3", "**.mp4", "**.ogg", "**.so"}
	var g []byte
	for _, s := range globs {
		g = append(g, pbStr(1, s)...)
	}
	// Play читает это поле как номер версии сборщика (1.2.3). Слово здесь роняет загрузку.
	tool := pbBytes(1, pbStr(2, "1.15.6"))
	if !libs {
		return pbCat(tool, pbBytes(3, g))
	}
	// optimizations.uncompress_native_libraries.enabled = false: иначе Play
	// оставит .so в APK и впишет extractNativeLibs=false — запускать будет нечего.
	opt := pbBytes(2, pbBytes(2, pbVar(1, 0)))
	return pbCat(tool, opt, pbBytes(3, g))
}

func protoXML(n *Node) []byte {
	return xmlNode(n, true)
}

func xmlNode(n *Node, root bool) []byte {
	return pbCat(pbBytes(1, xmlElement(n, root)), pbBytes(3, pbVar(1, 1)))
}

func xmlElement(n *Node, root bool) []byte {
	var b []byte
	if root {
		ns := pbCat(pbStr(1, "android"), pbStr(2, androidURI), pbBytes(3, pbVar(1, 1)))
		b = append(b, pbBytes(1, ns)...)
	}
	b = append(b, pbStr(3, n.Name)...)
	for _, a := range n.Attrs {
		b = append(b, pbBytes(4, xmlAttr(a))...)
	}
	for _, k := range n.Kids {
		b = append(b, pbBytes(5, xmlNode(k, false))...)
	}
	if n.Text != "" {
		text := pbCat(pbStr(2, n.Text), pbBytes(3, pbVar(1, 1)))
		b = append(b, pbBytes(5, text)...)
	}
	return b
}

func xmlAttr(a Attr) []byte {
	var b []byte
	if a.Android {
		b = append(b, pbStr(1, androidURI)...)
	}
	b = append(b, pbStr(2, a.Name)...)
	if a.Value.kind == typeString {
		b = append(b, pbStr(3, a.Value.str)...)
		if a.ResID != 0 {
			b = append(b, pbVar(5, uint64(a.ResID))...)
		}
		return b
	}
	b = append(b, pbStr(4, "")...)
	if a.ResID != 0 {
		b = append(b, pbVar(5, uint64(a.ResID))...)
	}
	b = append(b, pbBytes(6, compiledItem(a.Value))...)
	return b
}

func compiledItem(v Value) []byte {
	switch v.kind {
	case typeReference:
		return pbBytes(1, pbVar(2, uint64(v.data)))
	case typeIntDec:
		return pbBytes(7, pbVar(6, uint64(v.data)))
	case typeIntHex:
		return pbBytes(7, pbVar(7, uint64(v.data)))
	case typeIntBool:
		bit := uint64(0)
		if v.data != 0 {
			bit = 1
		}
		return pbBytes(7, pbVar(8, bit))
	case typeRGB8:
		return pbBytes(7, pbVar(10, uint64(v.data)))
	case typeARGB8:
		return pbBytes(7, pbVar(9, uint64(v.data)))
	default:
		return pbBytes(7, pbVar(6, uint64(v.data)))
	}
}

func resourceTableNamed(pkgName string, types []ResType) []byte {
	var body []byte
	body = append(body, pbBytes(1, pbVar(1, packageID))...)
	body = append(body, pbStr(2, pkgName)...)
	for ti, t := range types {
		var entries []byte
		for ei, e := range t.Entries {
			entries = append(entries, pbBytes(3, resEntry(ei, e))...)
		}
		tb := pbCat(pbBytes(1, pbVar(1, uint64(ti+1))), pbStr(2, t.Name), entries)
		body = append(body, pbBytes(3, tb)...)
	}
	table := pbBytes(2, body)
	table = append(table, pbBytes(4, pbCat(pbStr(1, "vwebview"), pbStr(2, "1")))...)
	return table
}

func resEntry(idx int, e ResEntry) []byte {
	var id []byte
	if idx == 0 {
		id = pbBytes(1, nil)
	} else {
		id = pbBytes(1, pbVar(1, uint64(idx)))
	}
	val := pbCat(pbBytes(1, nil), pbBytes(2, pbCat(pbBytes(1, nil), resPayload(e))))
	return pbCat(id, pbStr(2, e.Name), pbBytes(3, pbStr(2, "")), pbBytes(6, val))
}

func resPayload(e ResEntry) []byte {
	switch {
	case e.Style != nil:
		return pbBytes(5, styleBody(e.Style))
	case e.File != "":
		return pbBytes(4, fileRef(e.File))
	case e.Value != nil:
		return pbBytes(4, compiledItem(*e.Value))
	default:
		return nil
	}
}

func fileRef(p string) []byte {
	kind := uint64(0)
	switch {
	case strings.HasSuffix(p, ".xml"):
		kind = 3
	case strings.HasSuffix(p, ".png"):
		kind = 1
	}
	inner := pbCat(pbStr(1, p), pbVar(2, kind))
	return pbBytes(5, inner)
}

func styleBody(st *Style) []byte {
	ids := make([]int, 0, len(st.Items))
	for id := range st.Items {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	var entries []byte
	entries = append(entries, pbBytes(1, pbVar(2, uint64(st.Parent)))...)
	entries = append(entries, pbBytes(2, nil)...)
	for _, id := range ids {
		v := st.Items[uint32(id)]
		ent := pbCat(pbBytes(1, nil), pbBytes(3, pbVar(2, uint64(id))), pbBytes(4, compiledItem(v)))
		entries = append(entries, pbBytes(3, ent)...)
	}
	return pbBytes(2, entries)
}

func zipStore(entries []Entry) []byte {
	for i := range entries {
		entries[i].Store = true
	}
	data, _ := Zip(entries)
	return data
}
