package system

// Filter — тип файла в диалоге: подпись и маска («Картинки», «*.png;*.jpg»).
type Filter struct {
	Name    string
	Pattern string
}

// SaveOptions — диалог «сохранить как».
type SaveOptions struct {
	// Owner — окно-владелец (Window.Native()). Без него диалог не модальный.
	Owner   uintptr
	Title   string
	Name    string
	Filters []Filter
	// DefaultExt — расширение, если человек стёр своё.
	DefaultExt string
}
