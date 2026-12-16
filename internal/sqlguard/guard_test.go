package sqlguard

import (
	"os"
	"testing"
)

// 无允许根时保持旧语义：文件读取函数一律拒绝（fail-closed）。
func TestFileFuncRejectedWithoutRoots(t *testing.T) {
	cases := []string{
		"SELECT * FROM read_xlsx('/data/a.xlsx')",
		"SELECT * FROM read_parquet('/data/a.parquet')",
		"SELECT * FROM glob('/data/*')",
	}
	for _, sql := range cases {
		if IsReadOnlySQL(sql) {
			t.Fatalf("无允许根应拒绝文件读取：%s", sql)
		}
		if IsReadOnlySQLWithRoots(sql, nil) {
			t.Fatalf("roots 为空应拒绝文件读取：%s", sql)
		}
	}
}

// 允许根内的字面量路径放行；sheet/header 等非路径实参不参与根校验。
func TestFileFuncAllowedUnderRoots(t *testing.T) {
	roots := []string{"/data/go-table1-data"}
	cases := []string{
		"SELECT * FROM read_xlsx('/data/go-table1-data/personal_spaces/1/76/published/v1.xlsx', sheet='销售明细', header=true)",
		"SELECT \"子公司\", SUM(\"销售额\") AS s FROM read_xlsx('/data/go-table1-data/a.xlsx', header=true) GROUP BY \"子公司\"",
		"WITH t AS (SELECT * FROM read_xlsx('/data/go-table1-data/a.xlsx')) SELECT COUNT(*) FROM t",
		"SELECT * FROM read_parquet('/data/go-table1-data/a.parquet')",
	}
	for _, sql := range cases {
		if !IsReadOnlySQLWithRoots(sql, roots) {
			t.Fatalf("允许根内应放行：%s", sql)
		}
	}
}

// 越根路径、.. 穿越、相对路径、无字面量路径一律拒绝。
func TestFileFuncRejectedOutsideRoots(t *testing.T) {
	roots := []string{"/data/go-table1-data"}
	cases := []string{
		"SELECT * FROM read_xlsx('/etc/passwd')",
		"SELECT * FROM read_xlsx('/data/go-table1-data/../secret.xlsx')",
		"SELECT * FROM read_xlsx('/data/go-table1-data-other/a.xlsx')",
		"SELECT * FROM read_xlsx('relative/a.xlsx')",
		"SELECT * FROM read_xlsx(header=true)",
		"SELECT * FROM read_xlsx('/data/go-table1-data/ok.xlsx') UNION ALL SELECT * FROM read_xlsx('/etc/passwd')",
	}
	for _, sql := range cases {
		if IsReadOnlySQLWithRoots(sql, roots) {
			t.Fatalf("越根/非法路径应拒绝：%s", sql)
		}
	}
}

// 写操作禁令不受允许根影响；字符串数据里的关键词不误伤。
func TestWriteOpsStillForbiddenWithRoots(t *testing.T) {
	roots := []string{"/data"}
	if IsReadOnlySQLWithRoots("DROP TABLE t", roots) {
		t.Fatal("写操作应拒绝")
	}
	if IsReadOnlySQLWithRoots("SELECT * FROM read_xlsx('/data/a.xlsx') ; DELETE FROM t", roots) {
		t.Fatal("多语句夹带写操作应拒绝")
	}
	if !IsReadOnlySQLWithRoots("SELECT 'read_xlsx(/etc/passwd)' AS note", roots) {
		t.Fatal("字符串数据里的函数名不应误伤")
	}
	if !IsReadOnlySQLWithRoots("SELECT * FROM t WHERE name = 'DROP'", roots) {
		t.Fatal("字符串数据里的写关键词不应误伤")
	}
}

func TestSessionVariableStatements(t *testing.T) {
	allowed := []string{
		"SET VARIABLE probe = 42",
		"SET VARIABLE probe = 'a'",
		"RESET VARIABLE probe",
		"/* comment */ SET VARIABLE probe = 42",
	}
	for _, sql := range allowed {
		if !IsReadOnlySQL(sql) {
			t.Fatalf("会话变量语句应放行：%s", sql)
		}
	}
	rejected := []string{
		"SET memory_limit = '2GB'",
		"SET threads = 1",
		"RESET memory_limit",
		"SET VARIABLE probe = (DELETE FROM t)",
		"SET VARIABLE probe = 1; DELETE FROM t",
	}
	for _, sql := range rejected {
		if IsReadOnlySQL(sql) {
			t.Fatalf("引擎参数或夹带写操作应拒绝：%s", sql)
		}
	}
}

// 注释里的函数调用不参与校验；注释剥除后语句仍须合法。
func TestCommentsIgnoredForFileFuncs(t *testing.T) {
	roots := []string{"/data"}
	if !IsReadOnlySQLWithRoots("SELECT 1 -- read_xlsx('/etc/passwd')", roots) {
		t.Fatal("行注释里的调用不应误伤")
	}
	if !IsReadOnlySQLWithRoots("SELECT 1 /* read_xlsx('/etc/passwd') */", roots) {
		t.Fatal("块注释里的调用不应误伤")
	}
}

func TestGuardEnabled(t *testing.T) {
	old, existed := os.LookupEnv(GuardEnv)
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(GuardEnv, old)
			return
		}
		_ = os.Unsetenv(GuardEnv)
	})

	cases := []struct {
		name  string
		value string
		unset bool
		want  bool
	}{
		{name: "未设置", unset: true, want: false},
		{name: "空值", value: "", want: false},
		{name: "数字零", value: "0", want: false},
		{name: "false", value: "FALSE", want: false},
		{name: "off", value: " off ", want: false},
		{name: "no", value: "No", want: false},
		{name: "数字一", value: "1", want: true},
		{name: "true", value: "true", want: true},
		{name: "on", value: "ON", want: true},
		{name: "yes", value: "yes", want: true},
		{name: "无法识别按开启", value: "typo", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unset {
				if err := os.Unsetenv(GuardEnv); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Setenv(GuardEnv, tc.value)
			}
			if got := GuardEnabled(); got != tc.want {
				t.Fatalf("GuardEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}
