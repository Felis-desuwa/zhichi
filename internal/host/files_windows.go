//go:build windows

package host

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// userProfile 返回当前在电脑前登录的用户目录。agent 以 SYSTEM 运行，自己的 home 是系统目录，
// 要从控制台会话的用户令牌里取；没人登录时返回空。
func userProfile() string {
	if !AgentMode {
		h, _ := os.UserHomeDir()
		return h
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(windows.WTSGetActiveConsoleSessionId(), &tok); err != nil {
		return ""
	}
	defer tok.Close()
	dir, err := tok.GetUserProfileDirectory()
	if err != nil {
		return ""
	}
	return dir
}

func places() []fileItem {
	var items []fileItem
	if home := userProfile(); home != "" {
		for _, p := range []struct{ n, d string }{{"桌面", "Desktop"}, {"下载", "Downloads"}, {"文档", "Documents"}, {"图片", "Pictures"}} {
			full := filepath.Join(home, p.d)
			if st, err := os.Stat(full); err == nil && st.IsDir() {
				items = append(items, fileItem{N: p.n, P: full, D: true})
			}
		}
	}
	mask, _ := windows.GetLogicalDrives()
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, _ := windows.UTF16PtrFromString(root)
		if t := windows.GetDriveType(p); t == windows.DRIVE_FIXED || t == windows.DRIVE_REMOVABLE || t == windows.DRIVE_REMOTE {
			items = append(items, fileItem{N: root, P: root, D: true})
		}
	}
	return items
}

func hiddenFile(path string, info fs.FileInfo) bool {
	if a, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return a.FileAttributes&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0
	}
	return false
}

// uploadDir 是手机传上来的文件默认存放的位置：「下载\咫尺远程」。
func uploadDir() string {
	if home := userProfile(); home != "" {
		return filepath.Join(home, "Downloads", "咫尺远程")
	}
	return filepath.Join(os.Getenv("PUBLIC"), "Downloads", "咫尺远程")
}
