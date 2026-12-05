package engine

import "testing"

func TestIsReadOnlySQL(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want bool
	}{
		{name: "select", sql: "SELECT 1", want: true},
		{name: "cte", sql: "WITH x AS (SELECT 1) SELECT * FROM x", want: true},
		{name: "trailing semicolon", sql: "SELECT 1;", want: true},
		{name: "comment", sql: "-- hello\nSELECT 1", want: true},
		{name: "string contains keyword", sql: "SELECT 'ATTACH' AS word", want: true},
		{name: "attach", sql: "ATTACH 'Server=db;Database=sample' AS erp (TYPE mssql)", want: true},
		{name: "load and attach", sql: "LOAD mysql_scanner; ATTACH 'root:pwd@tcp(db:3306)/app' AS app (TYPE mysql); SELECT * FROM app.t", want: true},
		{name: "stacked with write", sql: "SELECT 1; DROP TABLE x", want: false},
		{name: "read file", sql: "SELECT * FROM read_csv('x.csv')", want: false},
		{name: "set", sql: "SET threads = 1", want: false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := IsReadOnlySQL(testCase.sql); got != testCase.want {
				t.Fatalf("IsReadOnlySQL(%q) = %v, want %v", testCase.sql, got, testCase.want)
			}
		})
	}
}
