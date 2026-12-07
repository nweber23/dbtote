package mysql

import (
	"io"
	"strings"
	"testing"
)

const sampleDump = "-- header\nSET NAMES utf8;\n" +
	"-- Table structure for table `users`\nCREATE TABLE `users` (id int);\nINSERT INTO `users` VALUES (1);\n" +
	"-- Table structure for table `orders`\nCREATE TABLE `orders` (id int);\nINSERT INTO `orders` VALUES (2);\n" +
	"/*!40103 SET TIME_ZONE=@OLD_TIME_ZONE */;\n-- Dump completed\n"

func TestFilterTables_KeepsOnlyRequestedSections(t *testing.T) {
	out, err := io.ReadAll(filterTables(strings.NewReader(sampleDump), []string{"orders"}))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"-- header", "`orders`", "INSERT INTO `orders`", "SET TIME_ZONE", "Dump completed"} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "`users`") {
		t.Errorf("output still contains the users table:\n%s", got)
	}
}
