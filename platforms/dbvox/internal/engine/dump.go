package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dbvox/internal/storage"
)

// Report — итог проверки файла базы. Tail — байт после последнего целого пакета (обрыв
// записи): их отбросит следующее открытие. Damaged — битые участки посреди файла (порча
// диска): открытие пропустит их, прочитает пакеты после и перепишет файл.
type Report struct {
	Stats
	Version int              `json:"version"` // версия формата файла
	Tail    int64            `json:"tail"`
	Damaged []storage.Damage `json:"damaged"`
}

// OK — файл цел: ни оборванного хвоста, ни битых участков.
func (r Report) OK() bool { return r.Tail == 0 && len(r.Damaged) == 0 }

// Check проверяет файл по CRC всех пакетов, ничего не меняя и без блокировки: можно при
// открытой базе (недописанный в этот момент пакет покажется хвостом).
func Check(path string) (Report, error) {
	d, err := Open(path, Options{ReadOnly: true})
	if err != nil {
		return Report{}, err
	}
	defer d.Close()
	st, err := os.Stat(path)
	if err != nil {
		return Report{}, err
	}
	return Report{Stats: d.Stats(), Version: d.version, Tail: st.Size() - d.size, Damaged: d.damaged}, nil
}

// Data — содержимое базы для выгрузки и восстановления: коллекция → ключ → значение. Номера
// коллекций (Serial) — в служебной «коллекции» SeqData: коллекция → номер; метаданные
// (кодеки, версия схемы) — в своих служебных коллекциях с префиксом «$».
type Data map[string]map[string]json.RawMessage

// SeqData — имя номеров коллекций в Data; у настоящих коллекций такого имени быть не может
// (reservedPrefix).
const SeqData = reservedPrefix + "seq"

// metaColls — служебные коллекции, которые переносятся выгрузкой.
var metaColls = []string{codecColl, schemaColl}

// Export — все записи базы, номера коллекций и метаданные. Значения должны быть JSON (так
// пишут Table и Value); иначе — ошибка с именем записи: выгрузка, которую нельзя прочитать,
// хуже отказа.
func (d *DB) Export(ctx context.Context) (Data, error) {
	out := Data{}
	d.mu.RLock()
	if len(d.seqs) > 0 {
		seqs := map[string]json.RawMessage{}
		for c, n := range d.seqs {
			seqs[c] = json.RawMessage(fmt.Sprint(n))
		}
		out[SeqData] = seqs
	}
	colls := d.userCollsLocked()
	for _, c := range metaColls {
		if d.index[c] != nil {
			colls = append(colls, c)
		}
	}
	d.mu.RUnlock()
	for _, coll := range colls {
		m := map[string]json.RawMessage{}
		for r, err := range d.Range(coll, "", "") {
			if err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !json.Valid(r.Value) {
				return nil, fmt.Errorf("dbvox %s: %s/%s — не JSON", d.name(), coll, r.Key)
			}
			m[r.Key] = r.Value
		}
		if len(m) > 0 {
			out[coll] = m
		}
	}
	return out, nil
}

// Replace заменяет содержимое базы целиком: снимок текущего состояния, один пакет
// «удалить всё и записать data», уплотнение. Возвращает путь снимка — откат восстановления.
// Номера коллекций только поднимаются до выгруженных: номер, выданный после выгрузки, не
// выдаётся снова. Приложение, держащее данные базы в памяти, после Replace их перечитывает.
// Ключ записи не совпал с объявленным Key — ErrKeyMismatch, база и snapshots/ не тронуты.
func (d *DB) Replace(ctx context.Context, data Data) (string, error) {
	d.mu.RLock()
	err := d.checkData(data)
	d.mu.RUnlock()
	if err != nil {
		return "", err
	}
	snap, err := d.Snapshot("restore")
	if err != nil {
		return "", err
	}
	err = d.Tx(func(tx *Tx) error {
		d.mu.RLock()
		var del [][2]string
		for coll, c := range d.index {
			for k := range c.m {
				del = append(del, [2]string{coll, k})
			}
		}
		d.mu.RUnlock()
		for _, ck := range del {
			tx.ops = append(tx.ops, storage.Op{Kind: storage.OpDel, Coll: ck[0], Key: ck[1]})
		}
		for coll, m := range data {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch {
			case coll == SeqData:
				for c, n := range m {
					var x uint64
					if err := json.Unmarshal(n, &x); err != nil {
						return fmt.Errorf("%s/%s: %w", SeqData, c, err)
					}
					tx.raiseSeq(c, x)
				}
				continue
			case strings.HasPrefix(coll, reservedPrefix) && coll != codecColl && coll != schemaColl:
				return fmt.Errorf("dbvox: неизвестная служебная коллекция %q в выгрузке", coll)
			}
			for k, v := range m {
				var b bytes.Buffer
				if err := json.Compact(&b, v); err != nil {
					return fmt.Errorf("%s/%s: %w", coll, k, err)
				}
				if strings.HasPrefix(coll, reservedPrefix) {
					tx.ops = append(tx.ops, storage.Op{Kind: storage.OpPut, Coll: coll, Key: k, Val: b.Bytes()})
				} else {
					tx.Put(coll, k, b.Bytes())
				}
			}
		}
		return nil
	})
	if err != nil {
		return snap, err
	}
	return snap, d.Compact(ctx)
}

// Backup пишет в w согласованную копию файла базы — все целые пакеты на момент вызова — без
// остановки записи: файл только дописывается, поэтому копируется его начало до текущего
// конца. Автоуплотнение на время копии откладывается. Возвращает число записанных байт.
func (d *DB) Backup(ctx context.Context, w io.Writer) (int64, error) {
	// файл и его конец меняются только под wmu; дальше копия держит fileMu, а не wmu —
	// запись идёт, уплотнение ждёт
	d.wmu.Lock()
	if d.f == nil {
		d.wmu.Unlock()
		return 0, ErrClosed
	}
	d.backups.Add(1)
	defer d.backups.Add(-1)
	f, size := d.f, d.size
	d.fileMu.RLock()
	d.wmu.Unlock()
	defer d.fileMu.RUnlock()
	r := io.NewSectionReader(f, 0, size)
	buf := make([]byte, 1<<20)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		k, err := r.Read(buf)
		if k > 0 {
			m, werr := w.Write(buf[:k])
			n += int64(m)
			if werr != nil {
				return n, werr
			}
		}
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

// VerifyBackup проверяет бэкап (Backup или файл базы) по CRC всех пакетов.
func VerifyBackup(r io.Reader) (Report, error) {
	tmp, err := os.CreateTemp("", "dbvox-verify-*.vdb")
	if err != nil {
		return Report{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		return Report{}, err
	}
	if err := tmp.Close(); err != nil {
		return Report{}, err
	}
	return Check(tmp.Name())
}

// RestoreBackup ставит бэкап из r на место файла базы path. База не должна быть открыта
// (иначе ErrLocked); бэкап проверяется до замены, битый не ставится. Прежний файл, если был,
// копируется в snapshots/. Возвращает путь этой копии (пусто — файла не было).
func RestoreBackup(path string, r io.Reader) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmpPath := path + ".restore"
	tmp, err := os.OpenFile(tmpPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return "", err
	}
	tmp.Close()
	rep, err := Check(tmpPath)
	if err == nil && !rep.OK() {
		err = fmt.Errorf("dbvox: бэкап повреждён: хвост %d байт, битых участков %d", rep.Tail, len(rep.Damaged))
	}
	if err != nil {
		os.Remove(tmpPath)
		return "", err
	}

	cur, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		os.Remove(tmpPath)
		return "", err
	}
	if err := storage.LockFile(cur); err != nil {
		cur.Close()
		os.Remove(tmpPath)
		return "", err
	}
	var snap string
	if st, err := cur.Stat(); err == nil && st.Size() > 0 {
		dir := filepath.Join(filepath.Dir(path), "snapshots")
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		snap = filepath.Join(dir, fmt.Sprintf("%s-before-restore-%s.vdb", base, time.Now().Format("20060102-150405.000")))
		err := os.MkdirAll(dir, 0o700)
		if err == nil {
			err = copyFile(snap, cur, st.Size())
		}
		if err != nil {
			cur.Close()
			os.Remove(tmpPath)
			return "", fmt.Errorf("копия перед восстановлением: %w", err)
		}
	}
	nf, err := os.OpenFile(tmpPath, os.O_RDWR, 0)
	if err != nil {
		cur.Close()
		return "", err
	}
	if err := storage.LockFile(nf); err != nil {
		nf.Close()
		cur.Close()
		return "", err
	}
	f, err := storage.ReplaceFile(cur, nf, tmpPath, path)
	if f != nil {
		f.Close()
	}
	return snap, err
}

func copyFile(dst string, src io.ReaderAt, size int64) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.NewSectionReader(src, 0, size)); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
