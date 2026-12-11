package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Любые байты вместо тела кадра — не паника, а отказ.
func FuzzDecodeBody(f *testing.F) {
	frame, _ := EncodeFrame(1, []Op{{Kind: OpPut, Coll: "c", Key: "k", Val: []byte("v")}, {Kind: OpDel, Coll: "c", Key: "x"}})
	f.Add(frame[FrameHead:])
	f.Fuzz(func(t *testing.T, b []byte) {
		_, ops, err := DecodeBody(b, Version)
		if err != nil {
			return
		}
		for _, o := range ops {
			if o.ValOff-FrameHead+o.ValLen > len(b) {
				t.Fatal("значение за пределами кадра")
			}
		}
	})
}

// Любые байты вместо файла — чтение без паники; всё, что отдано как целое, лежит внутри файла,
// и пропущенные участки не пересекаются с прочитанными кадрами.
func FuzzScanAll(f *testing.F) {
	for _, v := range []string{"v1", "v2", "v3"} {
		if b, err := os.ReadFile(filepath.Join("..", "engine", "testdata", v+".vdb")); err == nil {
			f.Add(b)
		}
	}
	f1, _ := EncodeFrame(1, []Op{{Kind: OpPut, Coll: "c", Key: "k", Val: []byte(`"v"`)}})
	f2, _ := EncodeFrame(2, []Op{SeqOp("c", 7)})
	f.Add(append(append(Header(), f1...), f2...))
	f.Fuzz(func(t *testing.T, b []byte) {
		size := int64(len(b))
		if size < HeaderSize {
			return // файл короче заголовка вызывающий разбирает сам
		}
		var prevEnd int64 = HeaderSize
		res, err := ScanAll(bytes.NewReader(b), size, max(ReadHeader(b[:HeaderSize]), 1), func(off int64, _ uint64, ops []RawOp) {
			if off < prevEnd {
				t.Fatalf("кадр на %d раньше конца предыдущего %d", off, prevEnd)
			}
			for _, o := range ops {
				if off+int64(o.ValOff+o.ValLen) > size {
					t.Fatal("значение за пределами файла")
				}
			}
			prevEnd = off + FrameHead
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.End > size {
			t.Fatalf("конец %d за пределами файла %d", res.End, size)
		}
		for _, d := range res.Damaged {
			if d.Offset < HeaderSize || d.Bytes <= 0 || d.Offset+d.Bytes > size {
				t.Fatalf("пропуск %+v вне файла %d", d, size)
			}
		}
	})
}
