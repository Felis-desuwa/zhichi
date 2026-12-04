package host

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// Config 是被控端配置，放在 config/host.json（不入库）。
type Config struct {
	Server   string `json:"server"`    // wss://你的域名/ws
	Token    string `json:"token"`     // 服务器口令
	DeviceID string `json:"device_id"` // 首次运行自动生成
	Name     string `json:"name"`
	Key      string `json:"key"` // 由设备密码派生，-set-password 写入

	FFmpeg      string `json:"ffmpeg"`       // ffmpeg 路径，默认在 PATH 里找
	Encoder     string `json:"encoder"`      // auto | h264_nvenc | h264_amf | h264_qsv | libx264
	Source      string `json:"source"`       // desktop | test（测试图案，锁屏时调试用）
	Output      int    `json:"output"`       // 第几个显示器（DXGI 输出序号）
	FPS         int    `json:"fps"`          // 帧率
	BitrateKbps int    `json:"bitrate_kbps"` // 码率
	GOPSeconds  int    `json:"gop_seconds"`  // 关键帧间隔
	NVENCPreset string `json:"nvenc_preset"` // p1(最快)…p7(最好)
	Inject      *bool  `json:"inject"`       // 是否注入键鼠，默认 true
	Notice      *bool  `json:"notice"`       // 被控时屏幕顶部显示提示条，默认 true
	Capture     string `json:"capture"`      // 采集方式：auto（默认）| ddagrab（显卡）| gdigrab（GDI，没有显卡时用）
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", path, err)
	}
	c.defaults()
	return c, nil
}

func (c *Config) Save(path string) error {
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

func (c *Config) defaults() {
	if c.FFmpeg == "" {
		c.FFmpeg = "ffmpeg"
	}
	if c.Encoder == "" {
		c.Encoder = "auto"
	}
	if c.Source == "" {
		c.Source = "desktop"
	}
	if c.FPS == 0 {
		c.FPS = 60
	}
	if c.BitrateKbps == 0 {
		c.BitrateKbps = 15000
	}
	if c.GOPSeconds == 0 {
		c.GOPSeconds = 2
	}
	if c.NVENCPreset == "" {
		c.NVENCPreset = "p4"
	}
	if c.Name == "" {
		c.Name, _ = os.Hostname()
	}
}

func (c *Config) InjectEnabled() bool { return c.Inject == nil || *c.Inject }

func (c *Config) NoticeEnabled() bool { return c.Notice == nil || *c.Notice }

func (c *Config) Validate() error {
	switch {
	case c.Server == "":
		return errors.New("server 为空，例如 wss://你的域名/ws")
	case c.Token == "":
		return errors.New("token（服务器口令）为空")
	case c.DeviceID == "":
		return errors.New("device_id 为空")
	case c.Key == "":
		return errors.New("还没设置设备密码，先运行 zhichi-host -set-password")
	}
	_, err := c.KeyBytes()
	return err
}

func (c *Config) KeyBytes() ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(c.Key)
	if err != nil || len(k) != 32 {
		return nil, errors.New("key 格式不对，请重新 -set-password")
	}
	return k, nil
}
