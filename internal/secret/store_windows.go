package secret

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/itsthangtran/entraws/internal/atomicfile"
	"github.com/itsthangtran/entraws/internal/usererr"
)

// backend keeps files that only this Windows user can decrypt.
type backend struct {
	dir string
}

func newBackend(dir string) backend { return backend{dir} }

func (b backend) path(account string) string {
	return filepath.Join(b.dir, account+".dpapi")
}

func blob(data []byte) *windows.DataBlob {
	return &windows.DataBlob{Size: uint32(len(data)), Data: unsafe.SliceData(data)}
}

// take copies the bytes that Windows allocated, then frees them.
func take(out *windows.DataBlob) []byte {
	data := bytes.Clone(unsafe.Slice(out.Data, out.Size))
	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return data
}

func (b backend) get(_ context.Context, account string) (string, bool, error) {
	text, err := os.ReadFile(b.path(account))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	encrypted, err := base64.StdEncoding.DecodeString(string(text))
	var out windows.DataBlob
	if err == nil {
		err = windows.CryptUnprotectData(blob(encrypted), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return "", false, usererr.Wrap(err, "Windows cannot decrypt the saved AWS keys. Run entraws login again.")
	}
	return string(take(&out)), true, nil
}

func (b backend) set(_ context.Context, account, value string) error {
	var out windows.DataBlob
	err := windows.CryptProtectData(blob([]byte(value)), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	if err != nil {
		return usererr.Wrap(err, "Windows cannot encrypt the AWS keys.")
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return err
	}
	return atomicfile.Write(b.path(account), []byte(base64.StdEncoding.EncodeToString(take(&out))), 0o600)
}
