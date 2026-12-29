package phones

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const auroraName = "AuroraStore.apk"

// The release agent carries an exact copy of the reviewed F-Droid artifact.
// Leave unconfigured boards and custom packages alone, even if offline.
func (s *Service) PreparePlayAurora() (string, error) {
	if s.cfg.GappsImages[15] == "" && s.cfg.GappsImages[16] == "" {
		return "未配置商店镜像", nil
	}
	base := filepath.Join(s.preinstallDir(), auroraName)
	info, err := os.Lstat(base)
	if os.IsNotExist(err) {
		return "未配置共享包", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "保留自定义共享包", nil
	}
	sum, err := payloadHash(base)
	if err != nil {
		return "", err
	}
	if sum != aurora484 {
		return "保留自定义共享包", nil
	}
	dir := filepath.Join(s.cfg.DataDir, "preinstall-store")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	di, err := os.Lstat(dir)
	if err != nil || !di.IsDir() {
		return "", fmt.Errorf("专用目录不可用")
	}
	dst := filepath.Join(dir, auroraName)
	if st, err := os.Lstat(dst); err == nil {
		if st.Mode().IsRegular() {
			if hash, err := payloadHash(dst); err == nil && hash == aurora486 {
				return "4.8.6 已就绪", nil
			}
		}
		return "", fmt.Errorf("专用包校验失败，保留原文件")
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if s.cfg.Tools == nil {
		return "", fmt.Errorf("未打包商店资源")
	}
	apk, err := fs.ReadFile(s.cfg.Tools, "aurora-play-78.apk")
	if err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", sha256.Sum256(apk)) != aurora486 {
		return "", fmt.Errorf("内置 Aurora 摘要不符")
	}
	tmp, err := os.CreateTemp(dir, ".aurora-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(apk); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	// Publish without replacing a file created by a concurrent installer.
	if err := os.Link(tmp.Name(), dst); err != nil {
		return "", err
	}
	return "4.8.6 已自动准备", nil
}
