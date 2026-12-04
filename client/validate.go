package client

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	// fieldPattern 限制附件别名，避免把任意字符串拼进 SQL。
	fieldPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// sheetRangePattern 只允许 A1、A1:D8 这类 Excel 区域。
	sheetRangePattern = regexp.MustCompile(`^[A-Za-z]{1,3}[1-9][0-9]*(:[A-Za-z]{1,3}[1-9][0-9]*)?$`)
)

func validateSheetRange(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if !sheetRangePattern.MatchString(value) {
		return fmt.Errorf("XLSX 区域 %q 不合法，应形如 A1 或 A4:D8", value)
	}
	return nil
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func quoteString(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}
