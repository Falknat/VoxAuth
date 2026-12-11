package apk

// Кодирование protobuf, которым Play читает манифест и таблицу ресурсов бандла.
// Раскладка полей сверена с выводом aapt2 convert --output-format proto.

func pbUvar(v uint64) []byte {
	var b []byte
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func pbKey(field, wire int) []byte {
	return pbUvar(uint64(field<<3 | wire))
}

func pbVar(field int, v uint64) []byte {
	return append(pbKey(field, 0), pbUvar(v)...)
}

func pbBytes(field int, data []byte) []byte {
	return append(append(pbKey(field, 2), pbUvar(uint64(len(data)))...), data...)
}

func pbStr(field int, s string) []byte {
	return pbBytes(field, []byte(s))
}

func pbCat(parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
