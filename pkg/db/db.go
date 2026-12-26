package db 

import "database/sql"

func connectToDB() (*sql.DB, error) {
	db, err := sql.Open("sqlite", "db/db")
	if err != nil {
		return nil, err
	}
	return db, nil
}

func CloseDB(db *sql.DB) error {
	if db != nil {
		return db.Close()
	}
	return nil
}