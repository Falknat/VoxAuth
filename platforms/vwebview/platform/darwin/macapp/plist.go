package macapp

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"sort"
	"strconv"
)

// Список свойств Apple (plist) в XML: значения — string, bool, int, []byte,
// []any, dict. Ключи словаря пишутся по порядку, как у системных
// инструментов: от этого зависит хеш файла в подписи.

type dict map[string]any

func plistDoc(root any) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	plistValue(&b, root, 0)
	b.WriteString("</plist>\n")
	return b.Bytes()
}

func indent(b *bytes.Buffer, n int) {
	for i := 0; i < n; i++ {
		b.WriteByte('\t')
	}
}

func plistValue(b *bytes.Buffer, v any, depth int) {
	indent(b, depth)
	switch x := v.(type) {
	case string:
		b.WriteString("<string>")
		xml.EscapeText(b, []byte(x))
		b.WriteString("</string>\n")
	case bool:
		if x {
			b.WriteString("<true/>\n")
		} else {
			b.WriteString("<false/>\n")
		}
	case int:
		b.WriteString("<integer>" + strconv.Itoa(x) + "</integer>\n")
	case []byte:
		b.WriteString("<data>\n")
		indent(b, depth)
		b.WriteString(base64.StdEncoding.EncodeToString(x))
		b.WriteString("\n")
		indent(b, depth)
		b.WriteString("</data>\n")
	case []any:
		if len(x) == 0 {
			b.WriteString("<array/>\n")
			return
		}
		b.WriteString("<array>\n")
		for _, item := range x {
			plistValue(b, item, depth+1)
		}
		indent(b, depth)
		b.WriteString("</array>\n")
	case dict:
		if len(x) == 0 {
			b.WriteString("<dict/>\n")
			return
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("<dict>\n")
		for _, k := range keys {
			indent(b, depth+1)
			b.WriteString("<key>")
			xml.EscapeText(b, []byte(k))
			b.WriteString("</key>\n")
			plistValue(b, x[k], depth+1)
		}
		indent(b, depth)
		b.WriteString("</dict>\n")
	default:
		panic("macapp: значение plist неизвестного вида")
	}
}

func strs(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}
