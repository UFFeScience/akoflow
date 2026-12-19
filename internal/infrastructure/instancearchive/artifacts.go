package instancearchive

import (
	"archive/zip"
	"os"
	"path/filepath"
)

// A deployment can mount its artifact store and daemon state under the same
// directory. Only the redacted database snapshot belongs in an export.
func (s *Service) addArtifacts(archive *zip.Writer) error {
	root, err := filepath.Abs(s.artifacts)
	if err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	state, err := filepath.EvalSymlinks(filepath.Dir(s.databasePath))
	if err != nil {
		return err
	}
	credentials := filepath.Join(state, "credentials")
	db := filepath.Join(state, filepath.Base(s.databasePath))
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if relative, err := filepath.Rel(credentials, path); err == nil && filepath.IsLocal(relative) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		switch path {
		case db, db + "-wal", db + "-shm", db + "-journal":
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return addFile(archive, filepath.ToSlash(filepath.Join("artifacts", relative)), path)
	})
}
