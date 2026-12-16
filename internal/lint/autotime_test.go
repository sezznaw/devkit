package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const autoTimeModels = `package mysql

type Bet struct {
	ID        int64     ` + "`gorm:\"column:id;primaryKey;type:bigint;default:0\"`" + `
	Amount    int64     ` + "`gorm:\"column:amount;type:bigint;not null;default:0\"`" + `
	BadTag    int64     ` + "`gorm:\"column:a;type:bigint;not null;default:0;autoCreateTime:milli\"`" + `
	BadAlone  int64     ` + "`gorm:\"column:b;type:bigint;default:0;autoUpdateTime\"`" + `
	CreatedAt int64     ` + "`gorm:\"column:created_at;type:bigint;not null;default:0\"`" + `
	UpdatedAt int64     ` + "`gorm:\"column:updated_at;type:bigint;not null;default:0;autoUpdateTime:false\"`" + `
}

type Order struct {
	CreatedAt int64 ` + "`gorm:\"column:created_at;type:bigint;not null;autoCreateTime:milli\"`" + `
	UpdatedAt int64 ` + "`gorm:\"column:updated_at;type:bigint;default:0\"`" + `
	Other     int64 ` + "`gorm:\"column:c;default:0;autoCreateTime\"` //devkit:lint-ignore auto-time-default" + `
}

type Text struct {
	CreatedAt time.Time ` + "`gorm:\"column:created_at;type:datetime(3);default:CURRENT_TIMESTAMP(3)\"`" + `
	UpdatedAt string    ` + "`gorm:\"column:updated_at;type:varchar(8);default:0\"`" + `
	NoTag     int64
}
`

func TestAutoTimeDefault(t *testing.T) {
	root, lib := t.TempDir(), t.TempDir()
	write := func(path, src string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(lib, "model", "mysql", "bet.go"), autoTimeModels)
	write(filepath.Join(lib, "model", "mysql", "bet_test.go"), autoTimeModels)
	write(filepath.Join(root, "repo", "row.go"), strings.ReplaceAll(autoTimeModels, "package mysql", "package repo"))

	fields := func(fs []Finding) string {
		var out []string
		for _, f := range fs {
			if f.Rule != autoTimeRule || f.Line == 0 {
				t.Errorf("finding %v", f)
			}
			out = append(out, f.File+" "+strings.Fields(f.Message)[0])
		}
		return strings.Join(out, ", ")
	}
	const inLib = "lib/model/mysql/bet.go "
	owners := map[string][]string{"ser-bet": {"Bet"}, "ser-order": {"Order"}}
	for _, c := range []struct {
		name, service, lib string
		goFiles            []string
		owners             map[string][]string
		want               string
	}{
		{"the owner of Bet", "ser-bet", lib, nil, owners, inLib + "Bet.BadTag, " + inLib + "Bet.BadAlone, " + inLib + "Bet.CreatedAt"},
		{"the owner of Order", "ser-order", lib, nil, owners, inLib + "Order.UpdatedAt"},
		{"a service that owns no table", "ser-api", lib, nil, owners, ""},
		{"a project without model_owners", "ser-api", lib, nil, nil, inLib + "Bet.BadTag, " + inLib + "Bet.BadAlone, " + inLib + "Bet.CreatedAt, " + inLib + "Order.UpdatedAt"},
		{"the service's own structs", "ser-api", "", []string{"repo/row.go"}, owners, "repo/row.go Bet.BadTag, repo/row.go Bet.BadAlone, repo/row.go Bet.CreatedAt, repo/row.go Order.UpdatedAt"},
		{"a project without lib/", "ser-api", filepath.Join(lib, "none"), nil, nil, ""},
	} {
		if got := fields(checkAutoTimeDefault(root, c.lib, c.service, c.goFiles, c.owners)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	// the way out it names depends on which time it is
	got := checkAutoTimeDefault(root, lib, "ser-order", nil, owners)
	if len(got) != 1 || !strings.Contains(got[0].Message, "`autoUpdateTime:false`") || !strings.Contains(got[0].Message, "`default:0`") {
		t.Errorf("message: %v", got)
	}
}
