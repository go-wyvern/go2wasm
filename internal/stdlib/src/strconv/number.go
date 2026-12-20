//go:build ignore

package strconv

type numberMessage struct{ text string }

func (m *numberMessage) Error() string { return m.text }
func numberError(text string) error    { return &numberMessage{text} }
