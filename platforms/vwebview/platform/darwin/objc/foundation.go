//go:build darwin && arm64

package objc

import (
	"strings"
	"unsafe"
)

const utf8Encoding = 4 // NSUTF8StringEncoding

// Str — NSString из строки Go, автоосвобождаемая.
func Str(s string) ID {
	// На неверном UTF-8 NSString вышел бы nil, а nil в setTitle: — исключение.
	s = strings.ToValidUTF8(s, "\uFFFD")
	ns := Class("NSString").Send("alloc")
	var p unsafe.Pointer
	if len(s) > 0 {
		p = unsafe.Pointer(unsafe.StringData(s))
	}
	ns = ns.Send("initWithBytes:length:encoding:", p, len(s), utf8Encoding)
	return ns.Autorelease()
}

// GoStr — строка Go из NSString. nil — пустая.
func GoStr(s ID) string {
	if s == 0 {
		return ""
	}
	return GoCStr(s.Msg("UTF8String").R0)
}

// Data — NSData с копией b, автоосвобождаемая.
func Data(b []byte) ID {
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	return Class("NSData").Send("dataWithBytes:length:", p, len(b))
}

// GoBytes — копия содержимого NSData.
func GoBytes(data ID) []byte {
	if data == 0 {
		return nil
	}
	return Bytes(data.Msg("bytes").R0, data.Int("length"))
}

// URL — NSURL из адреса; 0, если адрес не разобрался.
func URL(s string) ID {
	return Class("NSURL").Send("URLWithString:", s)
}

// FileURL — NSURL файла или папки.
func FileURL(path string) ID {
	return Class("NSURL").Send("fileURLWithPath:", path)
}

// GoURL — адрес NSURL строкой.
func GoURL(u ID) string {
	if u == 0 {
		return ""
	}
	return GoStr(u.Get("absoluteString"))
}

// Array — NSArray из объектов, автоосвобождаемый.
func Array(items ...ID) ID {
	var p unsafe.Pointer
	if len(items) > 0 {
		p = unsafe.Pointer(&items[0])
	}
	return Class("NSArray").Send("arrayWithObjects:count:", p, len(items))
}

// Items — объекты NSArray.
func Items(arr ID) []ID {
	if arr == 0 {
		return nil
	}
	n := arr.Int("count")
	out := make([]ID, n)
	for i := range out {
		out[i] = arr.Send("objectAtIndex:", i)
	}
	return out
}

// Dict — NSDictionary из пар ключ — значение, автоосвобождаемый.
func Dict(keys, values []ID) ID {
	if len(keys) != len(values) {
		panic("objc: ключей и значений поровну")
	}
	var kp, vp unsafe.Pointer
	if len(keys) > 0 {
		kp, vp = unsafe.Pointer(&keys[0]), unsafe.Pointer(&values[0])
	}
	return Class("NSDictionary").Send("dictionaryWithObjects:forKeys:count:", vp, kp, len(keys))
}

// Const — значение глобальной переменной-объекта системы, например
// NSString-константы. 0 — такой нет.
func Const(name string) ID {
	p := Symbol(0, name)
	if p == 0 {
		return 0
	}
	return *(*ID)(Ptr(p))
}

// Responds — объект понимает селектор.
func (o ID) Responds(sel string) bool {
	return o != 0 && o.Bool("respondsToSelector:", Sel(sel))
}

// Bool, Int, Float — NSNumber.
func NumBool(v bool) ID     { return Class("NSNumber").Send("numberWithBool:", v) }
func NumInt(v int) ID       { return Class("NSNumber").Send("numberWithInteger:", v) }
func NumFloat(v float64) ID { return Class("NSNumber").Send("numberWithDouble:", v) }
