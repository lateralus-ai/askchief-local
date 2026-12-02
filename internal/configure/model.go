// Package configure is the bridge's configuration screen: a local web page
// (and an unattended mode) where an administrator adds connections, sees what
// is in each database, chooses the tables, columns and functions Ask Chief
// may read, and applies exactly those grants.
package configure

import (
	"fmt"
	"sort"
	"strings"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
)

// Row is one table or function on the screen.
type Row struct {
	Key        string   `json:"key"`
	Schema     string   `json:"schema"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Module     string   `json:"module"`
	ModuleName string   `json:"module_name"`
	Purpose    string   `json:"purpose,omitempty"`
	Rows       *int64   `json:"rows,omitempty"`
	Read       bool     `json:"read"`
	Write      bool     `json:"write"`
	Columns    []Column `json:"columns,omitempty"`
	// Partial: only the ticked columns are granted.
	Partial bool `json:"partial"`
	// Sensitive is why the catalog leaves this object unticked.
	Sensitive string `json:"sensitive,omitempty"`
	Technical bool   `json:"technical,omitempty"`
	// New: in the catalog, but not when the screen last ran.
	New       bool `json:"new,omitempty"`
	InCatalog bool `json:"in_catalog,omitempty"`
}

// Column is one column of a table on the screen.
type Column struct {
	Name   string `json:"name"`
	Ticked bool   `json:"ticked"`
	// Excluded is why the catalog leaves this column out.
	Excluded string `json:"excluded,omitempty"`
}

// Module is a group of rows, in screen order.
type Module struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Description is what the module holds, from the catalog.
	Description string `json:"description,omitempty"`
}

const otherModule = "other"

// BuildRows merges the database's objects with the catalog's proposal and
// the saved selection. The first time (no saved selection) the product's
// pre-tick set is ticked (with pretick_rest, also every other table holding
// rows that is neither technical nor excluded); afterwards the saved choices
// are shown, and catalog objects the saved selection didn't know are marked
// new, never ticked.
func BuildRows(inv []db.Object, cat *catalog.Catalog, prod *catalog.Product, saved *config.Selection) ([]Row, []Module) {
	proposals := map[string]catalog.Object{}
	moduleNames := map[string]string{}
	var modules []Module
	if prod != nil {
		for _, m := range prod.Modules {
			moduleNames[m.ID] = m.Name
			modules = append(modules, Module{ID: m.ID, Name: m.Name, Description: m.Description})
		}
		for _, o := range prod.Objects {
			proposals[strings.ToLower(o.Key())] = o
		}
	}
	otherName := "Other (not used by Ask Chief)"
	if prod != nil && prod.PretickRest {
		otherName = "Other tables"
	}
	modules = append(modules, Module{ID: otherModule, Name: otherName})
	moduleNames[otherModule] = otherName
	var classify *catalog.Classifier
	if cat != nil {
		classify = cat.Classifier(prod)
	}

	savedGrants := map[string]config.Grant{}
	known := map[string]bool{}
	if saved != nil {
		for _, g := range saved.Objects {
			savedGrants[strings.ToLower(g.Key())] = g
		}
		for _, k := range saved.Known {
			known[strings.ToLower(k)] = true
		}
	}

	rows := make([]Row, 0, len(inv))
	for _, o := range inv {
		k := strings.ToLower(o.Key())
		r := Row{Key: o.Key(), Schema: o.Schema, Name: o.Name, Kind: o.Kind, Rows: o.Rows, Module: otherModule}
		p, inCat := proposals[k]
		if inCat {
			r.InCatalog = true
			r.Purpose = p.Purpose
			r.Sensitive = p.Sensitive
			if p.Module != "" {
				if _, ok := moduleNames[p.Module]; ok {
					r.Module = p.Module
				}
			}
		}
		r.ModuleName = moduleNames[r.Module]
		if !inCat && classify != nil && o.Kind == "table" {
			r.Technical = classify.Technical(o.Name)
			// An excluded table is shown as a sensitive object is: unticked,
			// with the reason.
			r.Sensitive = classify.Excluded(o.Name)
		}
		excluded := map[string]string{}
		var only map[string]bool
		if inCat {
			for _, e := range p.ExcludeColumns {
				excluded[strings.ToLower(e.Name)] = e.Reason
			}
			if len(p.Columns) > 0 {
				only = map[string]bool{}
				for _, c := range p.Columns {
					only[strings.ToLower(c)] = true
				}
			}
		}
		if saved == nil {
			// First run: the catalog's proposal.
			r.Read = inCat && p.Pretick && p.Sensitive == ""
			if !inCat && prod != nil && prod.PretickRest {
				// The rest: whole tables holding rows, neither technical
				// nor excluded.
				r.Read = o.Kind == "table" && !r.Technical && r.Sensitive == "" && o.Rows != nil && *o.Rows > 0
			}
			r.Partial = inCat && (len(p.Columns) > 0 || len(p.ExcludeColumns) > 0)
			for _, c := range o.Columns {
				lc := strings.ToLower(c)
				col := Column{Name: c, Excluded: excluded[lc]}
				switch {
				case only != nil:
					col.Ticked = only[lc]
				default:
					col.Ticked = col.Excluded == ""
				}
				if only != nil && !only[lc] && col.Excluded == "" {
					col.Excluded = "not needed by Ask Chief"
				}
				r.Columns = append(r.Columns, col)
			}
		} else {
			g, ok := savedGrants[k]
			r.Read = ok && g.Read
			r.Write = ok && g.Write
			r.Partial = ok && len(g.Columns) > 0
			ticked := map[string]bool{}
			for _, c := range g.Columns {
				ticked[strings.ToLower(c)] = true
			}
			for _, c := range o.Columns {
				lc := strings.ToLower(c)
				col := Column{Name: c, Excluded: excluded[lc]}
				if r.Partial {
					col.Ticked = ticked[lc]
				} else {
					col.Ticked = true
				}
				r.Columns = append(r.Columns, col)
			}
			r.New = inCat && !known[k]
		}
		rows = append(rows, r)
	}
	order := map[string]int{}
	for i, m := range modules {
		order[m.ID] = i
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Module != rows[j].Module {
			return order[rows[i].Module] < order[rows[j].Module]
		}
		return strings.ToLower(rows[i].Key) < strings.ToLower(rows[j].Key)
	})
	return rows, modules
}

// Choice is one ticked object as the screen sends it.
type Choice struct {
	Key   string `json:"key"`
	Write bool   `json:"write,omitempty"`
	// Columns, when set, limits the grant to these columns.
	Columns []string `json:"columns,omitempty"`
}

// ToGrants checks the screen's choices against the database's objects and
// turns them into grants: known objects only, known columns only, Write only
// on tables, never a view.
func ToGrants(inv []db.Object, choices []Choice) ([]config.Grant, error) {
	byKey := map[string]db.Object{}
	for _, o := range inv {
		byKey[strings.ToLower(o.Key())] = o
	}
	seen := map[string]bool{}
	out := make([]config.Grant, 0, len(choices))
	for _, c := range choices {
		k := strings.ToLower(c.Key)
		o, ok := byKey[k]
		if !ok {
			return nil, fmt.Errorf("%s: no such table or function in the database", c.Key)
		}
		if seen[k] {
			return nil, fmt.Errorf("%s: chosen twice", c.Key)
		}
		seen[k] = true
		g := config.Grant{Database: o.Database, Schema: o.Schema, Name: o.Name, Kind: o.Kind, Read: true}
		if c.Write {
			if o.Kind != "table" {
				return nil, fmt.Errorf("%s: only tables can be written to", c.Key)
			}
			g.Write = true
		}
		if len(c.Columns) > 0 {
			if o.Kind != "table" {
				return nil, fmt.Errorf("%s: only tables have columns to choose", c.Key)
			}
			cols := map[string]string{}
			for _, col := range o.Columns {
				cols[strings.ToLower(col)] = col
			}
			picked := map[string]bool{}
			for _, col := range c.Columns {
				real, ok := cols[strings.ToLower(col)]
				if !ok {
					return nil, fmt.Errorf("%s: no column %q", c.Key, col)
				}
				if !picked[strings.ToLower(col)] {
					picked[strings.ToLower(col)] = true
					g.Columns = append(g.Columns, real)
				}
			}
			if len(g.Columns) == len(o.Columns) {
				g.Columns = nil // every column: the whole table
			}
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Key()) < strings.ToLower(out[j].Key()) })
	return out, nil
}

// Preticked is the first run's proposal as choices (used by the unattended
// mode's "objects": "detected").
func Preticked(rows []Row) []Choice {
	var out []Choice
	for _, r := range rows {
		if !r.Read {
			continue
		}
		c := Choice{Key: r.Key, Write: r.Write}
		if r.Partial {
			for _, col := range r.Columns {
				if col.Ticked {
					c.Columns = append(c.Columns, col.Name)
				}
			}
		}
		out = append(out, c)
	}
	return out
}
