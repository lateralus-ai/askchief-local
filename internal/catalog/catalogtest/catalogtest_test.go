package catalogtest

import "testing"

func TestExample(t *testing.T) {
	c := Example()
	if c.Type != "mssql" || len(c.Products) == 0 || c.Products[0].Name != "Example ERP" {
		t.Fatalf("got %+v", c)
	}
}
