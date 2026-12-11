package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Dir — каталог баз: каждая база — файл <имя>.vdb, открывается по имени при первом обращении
// и держится открытой до Close. Снимки баз — в подкаталоге snapshots/.
type Dir struct {
	path string
	opt  Options

	mu     sync.Mutex
	dbs    map[string]*DB
	closed bool
}

// DirExt — расширение файлов баз в Dir.
const DirExt = ".vdb"

// ErrDirClosed — каталог баз закрыт.
var ErrDirClosed = errors.New("dbvox: каталог баз закрыт")

// OpenDir открывает (создаёт) каталог баз; opt — настройки каждой базы.
func OpenDir(path string, opts ...Options) (*Dir, error) {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	if !opt.ReadOnly {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	return &Dir{path: path, opt: opt, dbs: map[string]*DB{}}, nil
}

func (r *Dir) Path() string { return r.path }

func checkDBName(name string) error {
	bad := name == "" || len(name) > 200 || strings.ContainsAny(name, `/\:*?"<>|`) ||
		strings.HasPrefix(name, reservedPrefix) || strings.HasPrefix(name, ".") ||
		strings.TrimRight(name, " .") != name || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 })
	// имена устройств Windows: «nul.vdb» — не файл, а устройство
	dev := strings.ToUpper(name)
	if i := strings.IndexByte(dev, '.'); i >= 0 {
		dev = dev[:i]
	}
	switch dev {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		bad = true
	}
	if bad {
		return fmt.Errorf("%w: имя базы %q", ErrName, name)
	}
	return nil
}

// DB — база name (открывается при первом обращении, создаётся, если её нет).
func (r *Dir) DB(name string) (*DB, error) {
	if err := checkDBName(name); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrDirClosed
	}
	if d := r.dbs[name]; d != nil {
		return d, nil
	}
	d, err := Open(filepath.Join(r.path, name+DirExt), r.opt)
	if err != nil {
		return nil, err
	}
	r.dbs[name] = d
	return d, nil
}

// Names — базы каталога по имени: и открытые, и лежащие файлами.
func (r *Dir) Names() ([]string, error) {
	set := map[string]struct{}{}
	ents, err := os.ReadDir(r.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range ents {
		if n, ok := strings.CutSuffix(e.Name(), DirExt); ok && e.Type().IsRegular() && checkDBName(n) == nil {
			set[n] = struct{}{}
		}
	}
	r.mu.Lock()
	for n := range r.dbs {
		set[n] = struct{}{}
	}
	r.mu.Unlock()
	return slices.Sorted(maps.Keys(set)), nil
}

// Close закрывает все открытые базы; дальше DB вернёт ErrDirClosed.
func (r *Dir) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	var errs []error
	for _, n := range slices.Sorted(maps.Keys(r.dbs)) {
		if err := r.dbs[n].Close(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n, err))
		}
	}
	r.dbs = map[string]*DB{}
	return errors.Join(errs...)
}

// Export — выгрузка всех баз каталога: имя базы → Data.
func (r *Dir) Export(ctx context.Context) (map[string]Data, error) {
	names, err := r.Names()
	if err != nil {
		return nil, err
	}
	out := make(map[string]Data, len(names))
	for _, n := range names {
		d, err := r.DB(n)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		if out[n], err = d.Export(ctx); err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
	}
	return out, nil
}

// Restore заменяет содержимое баз из data (Replace каждой; базы, которых нет в data, не
// трогаются). Возвращает снимки до замены: имя базы → путь. Ошибка на одной базе — уже
// заменённые остаются заменёнными, их снимки в ответе.
func (r *Dir) Restore(ctx context.Context, data map[string]Data) (map[string]string, error) {
	snaps := map[string]string{}
	for _, n := range slices.Sorted(maps.Keys(data)) {
		d, err := r.DB(n)
		if err != nil {
			return snaps, fmt.Errorf("%s: %w", n, err)
		}
		snap, err := d.Replace(ctx, data[n])
		if snap != "" {
			snaps[n] = snap
		}
		if err != nil {
			return snaps, fmt.Errorf("%s: %w", n, err)
		}
	}
	return snaps, nil
}
