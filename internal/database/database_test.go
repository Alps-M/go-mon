package database

// database_test.go：仅覆盖不连库的纯件。
// Connect/Migrate 依赖真实 PostgreSQL 连接（建库、幂等执行迁移），
// 离线无法测试，连接逻辑此处跳过——该路径由 storage 包集成测试
// （GOMON_DATABASE_URL）与 hub 启动链路共同保障。
// 可纯测部分：
//   - parseVersion 迁移文件名 → 版本号解析；
//   - embed 清单完整性：所有迁移文件可读、版本号可解析且唯一
//     （防再犯 0017/0019 版本撞号事故）。
import (
	"io/fs"
	"testing"
)

func TestParseVersion(t *testing.T) {
	cases := []struct {
		name    string
		file    string
		want    int
		wantErr bool
	}{
		{"常规序号", "migrations/0001_init.sql", 1, false},
		{"多位序号", "migrations/0042_add_x.sql", 42, false},
		{"无前导零", "migrations/7_x.sql", 7, false},
		{"非数字开头", "migrations/init.sql", 0, true},
		{"字母前缀", "migrations/v0001.sql", 0, true},
		{"空文件名", "migrations/.sql", 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseVersion(c.file)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseVersion(%q) = %d, want 报错", c.file, got)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("parseVersion(%q) = %d, %v; want %d, nil", c.file, got, err, c.want)
			}
		})
	}
}

// TestEmbeddedMigrationsRegistry embed 清单完整性：
// 每个迁移文件可读、文件名可解析出版本号、版本号全局唯一。
func TestEmbeddedMigrationsRegistry(t *testing.T) {
	files, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("embed 迁移清单不应为空")
	}
	seen := map[int]string{}
	for _, f := range files {
		if _, err := migrationFS.ReadFile(f); err != nil {
			t.Fatalf("迁移文件 %s 不可读: %v", f, err)
		}
		v, err := parseVersion(f)
		if err != nil {
			t.Fatalf("迁移文件 %s 版本解析失败: %v", f, err)
		}
		if prev, dup := seen[v]; dup {
			t.Fatalf("迁移版本撞号: %d 同时出现在 %s 与 %s", v, prev, f)
		}
		seen[v] = f
	}
}
