package engine

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"dbvox/internal/storage"
)

const compactSuffix = ".compact"

// needCompact — мусора больше живого и больше compactMin. Вызывающий держит wmu или mu.
func (d *DB) needCompact() bool {
	g := d.size - storage.HeaderSize - d.live
	return g > d.opt.CompactMin && g > d.live
}

// Compact переписывает базу только живыми записями. Запись в базу на это время ждёт, чтение —
// нет (только на миг подмены файла); отмена ctx прерывает уплотнение, файл остаётся прежним.
// Идёт Backup — Compact дожидается его конца.
func (d *DB) Compact(ctx context.Context) error {
	// ждать бэкап до wmu: под ним ждала бы и запись
	for d.backups.Load() > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if d.f == nil {
		return ErrClosed
	}
	if d.readOnly {
		return ErrReadOnly
	}
	return d.compactLocked(ctx)
}

func (d *DB) autoCompact() {
	defer d.bg.Done()
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.compacting = false
	// бэкап держит файл: уплотнение ждало бы его под wmu, остановив запись, — отложить до
	// следующего пакета
	if d.f == nil || d.closing || d.backups.Load() > 0 || !d.needCompact() {
		return
	}
	if err := d.compactLocked(d.bgCtx); err != nil && d.bgCtx.Err() == nil {
		d.log.Error("база: не удалось уплотнить файл", "база", d.name(), "ошибка", err)
	}
}

// compactLocked — вызывающий держит wmu: индекс и файл никто не меняет, а читатели работают со
// старыми, пока новый файл пишется; mu на запись — только на подмену. Сбой до переименования
// оставляет старый файл нетронутым; после — новый файл уже полный.
func (d *DB) compactLocked(ctx context.Context) error {
	started := time.Now()
	tmpPath := d.path + compactSuffix
	tmp, err := os.OpenFile(tmpPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("dbvox %s: уплотнение: %w", d.name(), err)
	}
	fail := func(err error) error {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("dbvox %s: уплотнение: %w", d.name(), err)
	}
	if err := storage.LockFile(tmp); err != nil {
		return fail(err)
	}
	w := bufio.NewWriterSize(tmp, 1<<20)
	if _, err := w.Write(storage.Header()); err != nil {
		return fail(err)
	}

	index := map[string]*collIndex{}
	seqSize := map[string]uint32{}
	off, seq, live := int64(storage.HeaderSize), d.seq, int64(0)
	var batch []storage.Op
	pending := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		seq++
		frame, valOff := storage.EncodeFrame(seq, batch)
		if _, err := w.Write(frame); err != nil {
			return err
		}
		for i, o := range batch {
			if o.Kind == storage.OpSeq {
				seqSize[o.Coll] = uint32(o.Size())
				live += int64(o.Size())
				continue
			}
			c := index[o.Coll]
			m := c.m
			m[o.Key] = entry{off: off + int64(valOff[i]), n: uint32(len(o.Val)), size: uint32(o.Size()), rev: o.Rev}
			c.bytes += int64(o.Size())
			live += int64(o.Size())
		}
		off += int64(len(frame))
		batch, pending = batch[:0], 0
		return nil
	}
	for _, coll := range slices.Sorted(maps.Keys(d.index)) {
		old := d.index[coll]
		keys := old.sorted()
		// ключи пишутся по порядку — новый индекс получает их отсортированными сразу
		index[coll] = &collIndex{m: make(map[string]entry, len(old.m)), keys: slices.Clone(keys), cmp: old.cmp}
		for i, key := range keys {
			if i%1024 == 0 {
				if err := ctx.Err(); err != nil {
					return fail(err)
				}
			}
			e := old.m[key]
			val, err := d.readRaw(e)
			if err != nil {
				return fail(err)
			}
			o := storage.Op{Kind: storage.OpPut, Coll: coll, Key: key, Val: val, Rev: e.rev}
			if pending > 0 && pending+o.Size() > compactFrame {
				if err := flush(); err != nil {
					return fail(err)
				}
			}
			batch = append(batch, o)
			pending += o.Size()
		}
	}
	// номера — и у опустевших коллекций: иначе номер удалённой записи выдался бы снова
	for _, coll := range slices.Sorted(maps.Keys(d.seqs)) {
		batch = append(batch, storage.SeqOp(coll, d.seqs[coll]))
	}
	if err := flush(); err != nil {
		return fail(err)
	}
	if err := w.Flush(); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	d.fileMu.Lock()
	defer d.fileMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := storage.ReplaceFile(d.f, tmp, tmpPath, d.path)
	d.f = f
	if err != nil {
		return fmt.Errorf("dbvox %s: уплотнение: %w", d.name(), err)
	}
	d.index, d.size, d.live, d.seq, d.dirty = index, off, live, seq, false
	d.version = storage.Version
	d.seqSize = seqSize
	took := time.Since(started)
	d.met.compactions.Add(1)
	d.met.compactTime.Add(int64(took))
	d.met.lastCompact.Store(int64(took))
	return nil
}

// Snapshot — согласованный снимок базы (только целые пакеты) в snapshots/ рядом с файлом
// базы. reason попадает в имя файла. Возвращает путь снимка.
func (d *DB) Snapshot(reason string) (string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.f == nil {
		return "", ErrClosed
	}
	return d.snapshot(d.size, reason)
}

// snapshot копирует первые size байт файла в snapshots/<база>-<reason>-<время>.vdb.
// Вызывающий держит d.mu (или база ещё не отдана наружу).
func (d *DB) snapshot(size int64, reason string) (string, error) {
	dir := filepath.Join(filepath.Dir(d.path), "snapshots")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, fmt.Sprintf("%s-%s-%s.vdb", d.name(), reason, time.Now().Format("20060102-150405.000")))
	out, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, io.NewSectionReader(d.f, 0, size)); err != nil {
		out.Close()
		return "", err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return "", err
	}
	return p, out.Close()
}
