package db

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestDatabasesListsThemAndReadsTheTablesOfThoseItCanEnter(t *testing.T) {
	sqldb, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	mock.ExpectQuery(regexp.QuoteMeta("FROM sys.databases")).
		WillReturnRows(sqlmock.NewRows([]string{"name", "database_id", "access"}).
			AddRow("ACC]OUNTS", 6, 1).AddRow("BDELIA", 5, 1).AddRow("LOCKED", 7, 0).AddRow("master", 1, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT name FROM [ACC]]OUNTS].sys.tables")).
		WillReturnError(errors.New("denied"))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT name FROM [BDELIA].sys.tables")).
		WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("PLWO").AddRow("PLCMPN"))
	a := &Admin{db: sqldb, database: "master"}
	got, err := a.Databases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %+v", got)
	}
	byName := map[string]Database{}
	for _, d := range got {
		byName[d.Name] = d
	}
	if !byName["master"].System || byName["BDELIA"].System {
		t.Fatalf("system flags %+v", got)
	}
	if len(byName["BDELIA"].Tables) != 2 || byName["ACC]OUNTS"].Tables != nil || byName["LOCKED"].Tables != nil {
		t.Fatalf("tables %+v", got)
	}
	if !byName["ACC]OUNTS"].Unread || !byName["LOCKED"].Unread || byName["BDELIA"].Unread || byName["master"].Unread {
		t.Fatalf("unread %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
