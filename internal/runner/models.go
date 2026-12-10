// Package runner manages installed models and invokes the local ASR worker.
package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"ting/internal/model"
)

func LoadRegistry(path string) (model.ModelRegistry, error) {
	var registry model.ModelRegistry
	data, err := os.ReadFile(path)
	if err != nil {
		return registry, err
	}
	if err := json.Unmarshal(data, &registry); err != nil {
		return registry, err
	}
	if registry.Version != 1 {
		return registry, fmt.Errorf("unsupported model registry version %d", registry.Version)
	}
	ids := make(map[string]bool)
	for _, spec := range registry.Models {
		if spec.ID == "" || ids[spec.ID] || len(spec.Assets) == 0 {
			return registry, fmt.Errorf("invalid or duplicate model %q", spec.ID)
		}
		ids[spec.ID] = true
		for _, asset := range spec.Assets {
			if !localAssetPath(asset.TargetDir) || len(asset.CheckFiles) == 0 {
				return registry, fmt.Errorf("invalid target for model asset %q", asset.ID)
			}
			for _, name := range asset.CheckFiles {
				if !localAssetPath(name) {
					return registry, fmt.Errorf("invalid check file %q", name)
				}
			}
		}
	}
	return registry, nil
}

func localAssetPath(path string) bool {
	return filepath.IsLocal(path) && filepath.Clean(path) != "."
}

func ModelStatus(spec model.ModelSpec, modelsDir string) (model.ModelInfo, error) {
	info := model.ModelInfo{Spec: spec}
	root, err := os.OpenRoot(modelsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return info, nil
	}
	if err != nil {
		return info, err
	}
	defer root.Close()

	info.Installed = len(spec.Assets) > 0
	counted := make(map[string]bool)
	for _, asset := range spec.Assets {
		if !localAssetPath(asset.TargetDir) {
			return info, fmt.Errorf("invalid asset target %q", asset.TargetDir)
		}
		ready := len(asset.CheckFiles) > 0
		for _, name := range asset.CheckFiles {
			if !localAssetPath(name) {
				return info, fmt.Errorf("invalid asset check file %q", name)
			}
			stat, err := root.Stat(filepath.Join(asset.TargetDir, name))
			if errors.Is(err, fs.ErrNotExist) {
				ready = false
				continue
			}
			if err != nil {
				return info, err
			}
			ready = ready && stat.Mode().IsRegular() && stat.Size() > 0
		}
		info.Installed = info.Installed && ready
		target := filepath.ToSlash(filepath.Clean(asset.TargetDir))
		if !ready || counted[target] {
			continue
		}
		counted[target] = true
		err := fs.WalkDir(root.FS(), target, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.Type().IsRegular() {
				stat, err := entry.Info()
				if err != nil {
					return err
				}
				info.DiskBytes += stat.Size()
			}
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return info, err
		}
	}
	return info, nil
}

// DeleteModel removes private recognizer assets. VAD and punctuation assets are
// kept for reuse. Pass the registry models to protect shared recognizer paths.
func DeleteModel(spec model.ModelSpec, modelsDir string, registry ...model.ModelSpec) error {
	root, err := os.OpenRoot(modelsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	for _, asset := range spec.Assets {
		if asset.Kind != "asr" {
			continue
		}
		if !localAssetPath(asset.TargetDir) {
			return fmt.Errorf("invalid asset target %q", asset.TargetDir)
		}
		if !sharedTarget(spec, asset, registry) {
			if err := root.RemoveAll(asset.TargetDir); err != nil {
				return err
			}
		}
	}
	return nil
}

func sharedTarget(spec model.ModelSpec, asset model.ModelAsset, registry []model.ModelSpec) bool {
	for _, other := range registry {
		if other.ID == spec.ID {
			continue
		}
		for _, dependency := range other.Assets {
			rel, err := filepath.Rel(asset.TargetDir, dependency.TargetDir)
			if err == nil && filepath.IsLocal(rel) {
				return true
			}
		}
	}
	return false
}
