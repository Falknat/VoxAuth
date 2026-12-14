package core

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// Папки — свой порядок проектов на этом устройстве: проекты о них не знают, в перенос они не
// входят. Привязка помнит папку (Pairing.Folder, "" — общий список) и место в ней (Order). Папки
// лежат только в общем списке, вложенных нет. Order 0 — место не задано: такие стоят после
// расставленных, по времени привязки (новые — в конце).

// Folder — папка проектов.
type Folder struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Order   int    `json:"order,omitempty"`
	Created int64  `json:"created"`
}

// Layout — порядок целиком или его часть: Root — id папок и привязок общего списка, Folders —
// id привязок каждой папки. Чего нет в Layout, остаётся на месте; неизвестные id пропускаются.
type Layout struct {
	Root    []string            `json:"root"`
	Folders map[string][]string `json:"folders"`
}

var errNoFolder = errors.New("папки нет")

func folderName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("нужно название папки")
	}
	if len([]rune(s)) > 64 {
		return "", errors.New("имя длиннее 64 знаков")
	}
	return s, nil
}

// folderList — папки по порядку. Под c.mu.
func (c *Core) folderList() []Folder {
	out := make([]Folder, 0, len(c.folders))
	for _, f := range c.folders {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Created < out[j].Created
	})
	return out
}

// CreateFolder — новая папка: первой в общем списке, чтобы сразу было куда перетаскивать.
func (c *Core) CreateFolder(name string) (Folder, error) {
	name, err := folderName(name)
	if err != nil {
		return Folder{}, err
	}
	c.mu.Lock()
	top := 1
	for _, f := range c.folders {
		if f.Order != 0 && f.Order < top {
			top = f.Order
		}
	}
	for _, l := range c.links {
		l.mu.Lock()
		if l.p.Folder == "" && l.p.Order != 0 && l.p.Order < top {
			top = l.p.Order
		}
		l.mu.Unlock()
	}
	f := Folder{ID: "f" + randHex(6), Name: name, Order: top - 1, Created: time.Now().Unix()}
	c.folders[f.ID] = f
	c.mu.Unlock()
	if err := c.st.folders.Put(f.ID, f); err != nil {
		return Folder{}, err
	}
	c.changed()
	return f, nil
}

// RenameFolder — новое название папки.
func (c *Core) RenameFolder(id, name string) error {
	name, err := folderName(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	f, ok := c.folders[id]
	if ok {
		f.Name = name
		c.folders[id] = f
	}
	c.mu.Unlock()
	if !ok {
		return errNoFolder
	}
	if err := c.st.folders.Put(f.ID, f); err != nil {
		return err
	}
	c.changed()
	return nil
}

// DeleteFolder — папку убрать, её проекты — в конец общего списка.
func (c *Core) DeleteFolder(id string) error {
	c.mu.Lock()
	_, ok := c.folders[id]
	delete(c.folders, id)
	links := c.linkList()
	c.mu.Unlock()
	if !ok {
		return errNoFolder
	}
	for _, l := range links {
		if err := c.place(l, func(folder string) bool { return folder == id }, "", 0); err != nil {
			return err
		}
	}
	if err := c.st.folders.Delete(id); err != nil {
		return err
	}
	c.changed()
	return nil
}

// MoveToFolder — привязку в конец папки folder ("" — общего списка).
func (c *Core) MoveToFolder(id, folder string) error {
	c.mu.Lock()
	l := c.links[id]
	_, ok := c.folders[folder]
	c.mu.Unlock()
	if l == nil {
		return errNoPairing
	}
	if folder != "" && !ok {
		return errNoFolder
	}
	if err := c.place(l, nil, folder, 0); err != nil {
		return err
	}
	c.changed()
	return nil
}

// SetLayout — новый порядок (после перетаскивания на странице).
func (c *Core) SetLayout(in Layout) error {
	type spot struct {
		folder string
		order  int
	}
	spots := map[*link]spot{}
	var folders []Folder
	c.mu.Lock()
	for i, id := range in.Root {
		if f, ok := c.folders[id]; ok {
			if f.Order != i+1 {
				f.Order = i + 1
				c.folders[id] = f
				folders = append(folders, f)
			}
		} else if l := c.links[id]; l != nil {
			spots[l] = spot{"", i + 1}
		}
	}
	for fid, ids := range in.Folders {
		if _, ok := c.folders[fid]; !ok {
			continue
		}
		for i, id := range ids {
			if l := c.links[id]; l != nil {
				spots[l] = spot{fid, i + 1}
			}
		}
	}
	c.mu.Unlock()
	for _, f := range folders {
		if err := c.st.folders.Put(f.ID, f); err != nil {
			return err
		}
	}
	for l, s := range spots {
		if err := c.place(l, nil, s.folder, s.order); err != nil {
			return err
		}
	}
	c.changed()
	return nil
}

// place — привязку l в папку folder на место order и сохранить; only — переставлять, только если
// она сейчас в подходящей папке (nil — всегда). Страница не уведомляется.
func (c *Core) place(l *link, only func(folder string) bool, folder string, order int) error {
	l.mu.Lock()
	if only != nil && !only(l.p.Folder) || l.p.Folder == folder && l.p.Order == order {
		l.mu.Unlock()
		return nil
	}
	l.p.Folder, l.p.Order = folder, order
	p := l.p
	l.mu.Unlock()
	return c.st.pairings.Put(p.ID, p)
}
