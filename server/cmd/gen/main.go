// Command gen runs gorm.io/gen to generate type-safe DAO code under
// server/biz/dal/query, replacing the archived cloudwego/cwgo tool.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"gorm.io/gen"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

func main() {
	outPath := filepath.Join("biz", "dal", "query")
	g := gen.NewGenerator(gen.Config{
		OutPath:           outPath,
		Mode:              gen.WithDefaultQuery | gen.WithQueryInterface,
		FieldWithIndexTag: true,
		FieldWithTypeTag:  true,
	})
	g.ApplyBasic(
		model.PocBot{},
		model.ChangeEvent{},
	)
	g.Execute()
	if _, err := os.Stat(filepath.Join(outPath, "gen.go")); err != nil {
		fmt.Fprintf(os.Stderr, "gorm/gen output verification failed: %v\n", err)
		os.Exit(1)
	}
}
