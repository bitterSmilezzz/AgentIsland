package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

// ExportBundle serialises every tier into the portable bundle format.
func ExportBundle(dir string) (string, error) {
	list, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil {
		return "", err
	}
	payload, err := marshalJSON(ProfileBundle{SchemaVersion: 1, Profiles: list}, true)
	if err != nil {
		return "", errors.New("导出编码失败")
	}
	return string(payload), nil
}

// ExportToFile writes the bundle to a new file in directory. The name is
// create-new only: a colliding timestamp must fail rather than overwrite a
// file we did not write.
func ExportToFile(dir, directory string, nowMS int64) (string, error) {
	text, err := ExportBundle(dir)
	if err != nil {
		return "", err
	}
	name := "agentisland-profiles-" + strconv.FormatInt(nowMS, 10) + ".json"
	path := filepath.Join(directory, name)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", errors.New("下载目录不可写，或同名文件已存在；请稍后重试")
	}
	if _, err := file.WriteString(text); err != nil {
		file.Close()
		os.Remove(path)
		return "", errors.New("导出写入失败")
	}
	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(path)
		return "", errors.New("导出写入失败")
	}
	if err := file.Close(); err != nil {
		os.Remove(path)
		return "", errors.New("导出写入失败")
	}
	return path, nil
}

// ExportEncryptedToFile seals the bundle with the passphrase. The passphrase
// is used once, never written anywhere; the file contains ciphertext only.
func ExportEncryptedToFile(dir, directory string, nowMS int64, passphrase string) (string, error) {
	text, err := ExportBundle(dir)
	if err != nil {
		return "", err
	}
	container, err := EncryptBackup([]byte(text), passphrase)
	if err != nil {
		return "", errors.New("加密失败：" + err.Error())
	}
	name := "agentisland-profiles-" + strconv.FormatInt(nowMS, 10) + ".aibk"
	path := filepath.Join(directory, name)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", errors.New("下载目录不可写，或同名文件已存在；请稍后重试")
	}
	if _, err := file.Write(container); err != nil {
		file.Close()
		os.Remove(path)
		return "", errors.New("加密备份写入失败")
	}
	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(path)
		return "", errors.New("加密备份写入失败")
	}
	if err := file.Close(); err != nil {
		os.Remove(path)
		return "", errors.New("加密备份写入失败")
	}
	return path, nil
}

// PreviewEncryptedImport decrypts a container and previews the bundle inside
// without writing anything. A wrong passphrase reports the error instead of
// returning partial plaintext.
func PreviewEncryptedImport(dir string, container []byte, passphrase string) (ImportPreview, string, error) {
	plain, err := DecryptBackup(container, passphrase)
	if err != nil {
		return ImportPreview{}, "", err
	}
	text := string(plain)
	preview, err := PreviewImport(dir, text)
	if err != nil {
		return ImportPreview{}, "", err
	}
	return preview, text, nil
}
