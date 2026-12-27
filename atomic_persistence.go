package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Read at most max bytes and explicitly close the destination before any
// caller attempts an atomic replace. On Windows even our own read handle can
// prevent the replacement. A close failure is a read failure.
func readBoundedFile(path string, max int64) ([]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	b, e := io.ReadAll(io.LimitReader(f, max+1))
	closeErr := f.Close()
	if e != nil {
		return nil, e
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if int64(len(b)) > max {
		return nil, errors.New("文件超出安全大小限制")
	}
	return b, nil
}

// Always stage on the same volume, flush the complete new contents, close the
// temporary write handle, and replace without deleting the old file first.
// If any step fails the previous destination remains intact.
func atomicWriteJSON(path, prefix string, value any) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return errors.New("数据目录不可写")
	}
	f, e := os.CreateTemp(filepath.Dir(path), prefix+"-*.tmp")
	if e != nil {
		return errors.New("无法创建数据临时文件")
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(value)
	if e != nil {
		_ = f.Close()
		return errors.New("数据编码失败")
	}
	if e = f.Sync(); e != nil {
		_ = f.Close()
		return errors.New("数据同步失败")
	}
	if e = f.Close(); e != nil {
		return errors.New("数据临时文件关闭失败")
	}
	if e = atomicReplaceFile(f.Name(), path); e != nil {
		return errors.New("无法原子替换数据，旧文件保留；请检查文件占用、权限和磁盘空间")
	}
	return nil
}
