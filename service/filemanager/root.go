package filemanager

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

type Root struct {
	*os.Root
	chown   bool
	userID  int
	groupID int
}

func (r *Root) OpenRoot(name string) (*Root, error) {
	subRoot, err := r.Root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	return &Root{
		Root:    subRoot,
		chown:   r.chown,
		userID:  r.userID,
		groupID: r.groupID,
	}, nil
}

func (r *Root) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	if !r.chown || flag&os.O_CREATE == 0 {
		return r.Root.OpenFile(name, flag, perm)
	}
	if flag&os.O_EXCL != 0 {
		return r.createExcl(name, flag, perm)
	}
	for range 2 {
		file, err := r.createExcl(name, flag|os.O_EXCL, perm)
		if !errors.Is(err, os.ErrExist) {
			return file, err
		}
		file, err = r.Root.OpenFile(name, flag&^os.O_CREATE, perm)
		if !errors.Is(err, os.ErrNotExist) {
			return file, err
		}
		if _, lstatErr := r.Root.Lstat(name); !errors.Is(lstatErr, os.ErrNotExist) {
			return nil, err
		}
	}
	return r.createExcl(name, flag|os.O_EXCL, perm)
}

func (r *Root) createExcl(name string, flag int, perm os.FileMode) (*os.File, error) {
	file, err := r.Root.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	err = file.Chown(r.userID, r.groupID)
	if err != nil {
		file.Close()
		_ = r.Root.Remove(name)
		return nil, err
	}
	return file, nil
}

func (r *Root) Create(name string) (*os.File, error) {
	return r.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

func (r *Root) WriteFile(name string, data []byte, perm os.FileMode) error {
	file, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	return err
}

func (r *Root) Chown(name string) error {
	if r.chown {
		return r.Root.Chown(name, r.userID, r.groupID)
	}
	return nil
}

func (r *Root) Mkdir(name string, perm os.FileMode) error {
	err := r.Root.Mkdir(name, perm)
	if err != nil {
		return err
	}
	if r.chown {
		err = r.Root.Lchown(name, r.userID, r.groupID)
		if err != nil {
			_ = r.Root.Remove(name)
			return err
		}
	}
	return nil
}

func (r *Root) MkdirAll(path string, perm os.FileMode) error {
	if !r.chown {
		return r.Root.MkdirAll(path, perm)
	}
	dir, err := r.Root.Stat(path)
	if err == nil {
		if dir.IsDir() {
			return nil
		}
		return &os.PathError{Op: "mkdirat", Path: path, Err: syscall.ENOTDIR}
	}
	i := len(path)
	for i > 0 && os.IsPathSeparator(path[i-1]) {
		i--
	}
	j := i
	for j > 0 && !os.IsPathSeparator(path[j-1]) {
		j--
	}
	if j > 1 {
		err = r.MkdirAll(path[:j-1], perm)
		if err != nil {
			return err
		}
	}
	err = r.Root.Mkdir(path, perm)
	if err != nil {
		dir, statErr := r.Root.Stat(path)
		if statErr == nil && dir.IsDir() {
			return nil
		}
		return err
	}
	err = r.Root.Lchown(path, r.userID, r.groupID)
	if err != nil {
		_ = r.Root.Remove(path)
		return err
	}
	return nil
}

func (r *Root) ReadDir(name string) ([]os.DirEntry, error) {
	return fs.ReadDir(r.FS(), name)
}
