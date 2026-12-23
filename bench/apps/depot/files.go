package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"strconv"
)

// readRows reads a CSV file and leaves out its header line.
func readRows(path string) ([][]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%s: the file is empty", path)
	}
	return rows[1:], nil
}

func quantities(rows [][]string) ([]quantity, error) {
	var items []quantity
	for i, row := range rows {
		if len(row) != 2 {
			return nil, errors.New("the columns must be: sku,quantity")
		}
		n, err := strconv.Atoi(row[1])
		if err != nil || n < 0 {
			return nil, fmt.Errorf("line %d: %q is not a quantity", i+2, row[1])
		}
		items = append(items, quantity{SKU: row[0], Quantity: n})
	}
	return items, nil
}

func parcels(rows [][]string) ([]parcel, error) {
	var list []parcel
	for i, row := range rows {
		if len(row) != 4 {
			return nil, errors.New("the columns must be: order,name,city,grams")
		}
		grams, err := strconv.Atoi(row[3])
		if err != nil || grams <= 0 {
			return nil, fmt.Errorf("line %d: %q is not a weight in grams", i+2, row[3])
		}
		list = append(list, parcel{Order: row[0], Name: row[1], City: row[2], Grams: grams})
	}
	return list, nil
}
