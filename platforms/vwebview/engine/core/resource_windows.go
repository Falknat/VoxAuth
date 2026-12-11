//go:build windows

package core

import (
	"bytes"
	"net/http"
	"strings"
	"unsafe"

	"vwebview/platform/windows/com"
	"vwebview/platform/windows/w32"
	"vwebview/platform/windows/webview2"
)

// onResource — запрос страницы к адресу, отданному Serve. Обработчик работает
// в горутине, а движок ждёт ответа по отсрочке.
func (w *Window) onResource(args *com.Object) {
	var req *com.Object
	args.Call(webview2.ResReqRequest, uintptr(unsafe.Pointer(&req)))
	if req == nil {
		return
	}
	defer req.Release()

	url := getString(req, webview2.ReqUri)
	h := w.match(url)
	if h == nil {
		return
	}

	method := getString(req, webview2.ReqMethod)
	body := readContent(req)
	header := readHeaders(req)

	r, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	r.Header = header

	var deferral *com.Object
	args.Call(webview2.ResReqDeferral, uintptr(unsafe.Pointer(&deferral)))
	if deferral == nil {
		return
	}
	args.AddRef()

	go func() {
		rec := serveRecorded(h, r)

		finish := func() {
			defer args.Release()
			defer deferral.Release()
			defer deferral.Call(webview2.DeferralComplete)
			env := w.app.env
			if env == nil {
				return
			}
			if resp := response(env, rec); resp != nil {
				args.Call(webview2.ResReqPutResponse, uintptr(unsafe.Pointer(resp)))
				resp.Release()
			}
		}
		if !w.app.Dispatch(finish) {
			args.Release()
			deferral.Release()
		}
	}()
}

func (w *Window) match(url string) http.Handler {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bestRoute(w.routes, url)
}

func readContent(req *com.Object) []byte {
	var stream *com.Object
	req.Call(webview2.ReqContent, uintptr(unsafe.Pointer(&stream)))
	if stream == nil {
		return nil
	}
	defer stream.Release()

	var out []byte
	buf := make([]byte, 64*1024)
	for {
		var n uint32
		hr := stream.Call(webview2.StreamRead, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if com.Failed(hr) || n == 0 {
			return out
		}
	}
}

func readHeaders(req *com.Object) http.Header {
	header := http.Header{}
	var headers *com.Object
	req.Call(webview2.ReqHeaders, uintptr(unsafe.Pointer(&headers)))
	if headers == nil {
		return header
	}
	defer headers.Release()

	var it *com.Object
	headers.Call(webview2.HeadersIterator, uintptr(unsafe.Pointer(&it)))
	if it == nil {
		return header
	}
	defer it.Release()

	for {
		var has int32
		it.Call(webview2.IterHasCurrent, uintptr(unsafe.Pointer(&has)))
		if has == 0 {
			return header
		}
		var name, value *uint16
		it.Call(webview2.IterCurrent, uintptr(unsafe.Pointer(&name)), uintptr(unsafe.Pointer(&value)))
		header.Add(w32.TakeStr(name), w32.TakeStr(value))
		var next int32
		it.Call(webview2.IterMoveNext, uintptr(unsafe.Pointer(&next)))
		if next == 0 {
			return header
		}
	}
}

// response собирает ответ движка из записанного обработчиком.
func response(env *com.Object, rec *recorder) *com.Object {
	body := rec.body.Bytes()
	var stream uintptr
	if len(body) > 0 {
		stream, _, _ = w32.SHCreateMemStream.Call(uintptr(unsafe.Pointer(&body[0])), uintptr(len(body)))
	} else {
		stream, _, _ = w32.SHCreateMemStream.Call(0, 0)
	}

	var sb strings.Builder
	for name, values := range rec.header {
		for _, v := range values {
			sb.WriteString(name)
			sb.WriteString(": ")
			sb.WriteString(v)
			sb.WriteString("\r\n")
		}
	}

	var resp *com.Object
	env.Call(webview2.EnvCreateResourceResponse, stream, uintptr(rec.status),
		uintptr(unsafe.Pointer(w32.Str(http.StatusText(rec.status)))),
		uintptr(unsafe.Pointer(w32.Str(sb.String()))),
		uintptr(unsafe.Pointer(&resp)))
	if stream != 0 {
		(*com.Object)(w32.Ptr(stream)).Release()
	}
	return resp
}
