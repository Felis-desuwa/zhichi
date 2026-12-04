//go:build !windows

package host

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// 非 Windows 平台只用于编译检查和单元测试。

func Shutdown(string, int) error { return errors.New("仅支持 Windows") }
func RequestSAS() error          { return errors.New("仅支持 Windows") }

type clipboard struct{}

func startClipboard(func(string)) *clipboard    { return &clipboard{} }
func (*clipboard) Get() (string, bool)          { return "", false }
func (*clipboard) Set(string)                   {}
func startLoopback(io.Writer) (loopback, error) { return nil, errors.New("仅支持 Windows") }

func userProfile() string { h, _ := os.UserHomeDir(); return h }

func places() []fileItem {
	var items []fileItem
	if h := userProfile(); h != "" {
		items = append(items, fileItem{N: "主目录", P: h, D: true})
	}
	return append(items, fileItem{N: "/", P: "/", D: true})
}

func hiddenFile(_ string, info fs.FileInfo) bool { return strings.HasPrefix(info.Name(), ".") }

func uploadDir() string { return filepath.Join(userProfile(), "Downloads", "咫尺远程") }
