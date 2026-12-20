package phones

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func payloadHash(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func verifyBackup(path string, b Backup) error {
	if b.PayloadSHA == "" { // Original backups have no digest.
		if b.Format > 0 {
			return fmt.Errorf("备份缺少校验值")
		}
		_, err := os.Stat(path)
		return err
	}
	got, e := payloadHash(path)
	if e != nil {
		return e
	}
	if got != b.PayloadSHA {
		return fmt.Errorf("备份文件校验失败，保留当前手机数据")
	}
	return nil
}

// A crash during either rename must never be mistaken for an empty new phone.
func (s *Service) checkRestoreJournal(id string) error {
	_, e := os.Lstat(filepath.Join(s.phoneDir(id), ".restore-pending"))
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	return fmt.Errorf("上次恢复中断，请核对 .restore-pending 记录和回收站，未启动空白手机")
}
func (s *Service) swapRestore(id, next, target string) error {
	old := s.dataDir(id)
	isImage := false
	if _, e := os.Lstat(s.dataImage(id)); e == nil {
		isImage = true
		old = s.dataImage(id)
	} else if !os.IsNotExist(e) {
		return e
	}
	_, e := os.Lstat(old)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if os.IsNotExist(e) {
		return os.Rename(next, target)
	}
	trash := filepath.Join(s.trashDir(), id+"-restore-"+s.now().Format("20060102-150405"))
	if e = os.MkdirAll(s.trashDir(), 0700); e != nil {
		return e
	}
	if _, e = os.Lstat(trash); !os.IsNotExist(e) {
		return fmt.Errorf("回收站位置已占用，请稍后重试")
	}
	backup := trash
	if isImage {
		if e = os.Mkdir(trash, 0700); e != nil {
			return e
		}
		backup = filepath.Join(trash, "data.img")
		if target == s.dataDir(id) {
			if e = os.Remove(target); e != nil && !os.IsNotExist(e) {
				return e
			}
		}
	}
	journal := filepath.Join(s.phoneDir(id), ".restore-pending")
	if e = os.WriteFile(journal, []byte(old+"\n"+backup+"\n"+target+"\n"), 0600); e != nil {
		return e
	}
	if e = syncFile(journal); e != nil {
		return e
	}
	if e = syncFile(s.phoneDir(id)); e != nil {
		return e
	}
	if e = os.Rename(old, backup); e != nil {
		os.Remove(journal)
		return e
	}
	if e = os.Rename(next, target); e != nil {
		if restore := os.Rename(backup, old); restore != nil {
			return fmt.Errorf("切换失败 %v，原件在 %s：%w", e, backup, restore)
		}
		os.Remove(journal)
		return e
	}
	for _, dir := range []string{filepath.Dir(backup), s.trashDir(), s.phoneDir(id)} {
		if e = syncFile(dir); e != nil {
			return e
		}
	}
	return os.Remove(journal)
}
