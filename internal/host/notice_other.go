//go:build !windows

package host

type Notice struct{}

func StartNotice(Rect, func()) *Notice { return nil }
func (*Notice) Show(string)            {}
func (*Notice) Hide()                  {}
