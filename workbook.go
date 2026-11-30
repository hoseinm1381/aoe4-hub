package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
)

type sourceSheet struct {
	Name, Visibility string
	Rows             []sourceRow
}

type sourceRow struct {
	Number       int
	Cells        []string
	NumericCells map[int]bool
}

type sourceRecord map[string]string

func keyName(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "_", " ")), "_")
}

func (s sourceSheet) records(key string) []sourceRecord {
	var header []string
	var result []sourceRecord
	for _, row := range s.Rows {
		if header == nil {
			for _, value := range row.Cells {
				if keyName(value) == key {
					header = row.Cells
					break
				}
			}
			continue
		}
		line := make(sourceRecord)
		for index, cell := range row.Cells {
			if index < len(header) && header[index] != "" {
				field := keyName(header[index])
				value := strings.TrimSpace(cell)
				// Google Sheets stores numeric PINs as whole numbers in Apps Script.
				// Its XLSX export may append decimal zeroes to the same value.
				if field == "web_pin" && row.NumericCells[index] {
					whole, fraction, decimal := strings.Cut(value, ".")
					if decimal && whole != "" && fraction != "" &&
						strings.Trim(whole, "0123456789") == "" && strings.Trim(fraction, "0") == "" {
						value = whole
					}
				}
				line[field] = value
			}
		}
		if line[key] != "" {
			result = append(result, line)
		}
	}
	return result
}

func workbookData(filename string) ([]sourceSheet, string, error) {
	in, err := os.Open(filename)
	if err != nil {
		return nil, "", err
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, 32<<20))
	if err != nil {
		return nil, "", err
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, "", fmt.Errorf("read Excel export: %w", err)
	}
	files := make(map[string]*zip.File)
	for _, entry := range reader.File {
		files[entry.Name] = entry
	}
	read := func(name string, dest any) error {
		f := files[name]
		if f == nil {
			return fmt.Errorf("workbook is missing %s", name)
		}
		if f.UncompressedSize64 > 48<<20 {
			return fmt.Errorf("workbook entry %s is too large", name)
		}
		body, err := f.Open()
		if err != nil {
			return err
		}
		defer body.Close()
		return xml.NewDecoder(body).Decode(dest)
	}
	var relationships struct {
		Entries []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	var book struct {
		Sheets []struct {
			Name  string `xml:"name,attr"`
			State string `xml:"state,attr"`
			ID    string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := read("xl/workbook.xml", &book); err != nil {
		return nil, "", err
	}
	if err := read("xl/_rels/workbook.xml.rels", &relationships); err != nil {
		return nil, "", err
	}
	targets := make(map[string]string)
	for _, rel := range relationships.Entries {
		if strings.HasPrefix(rel.Target, "/") {
			targets[rel.ID] = strings.TrimPrefix(rel.Target, "/")
		} else {
			targets[rel.ID] = path.Join("xl", rel.Target)
		}
	}
	type richString struct {
		Text string   `xml:"t"`
		Runs []string `xml:"r>t"`
	}
	var shared struct {
		Entries []richString `xml:"si"`
	}
	if files["xl/sharedStrings.xml"] != nil {
		if err := read("xl/sharedStrings.xml", &shared); err != nil {
			return nil, "", err
		}
	}
	richText := func(s richString) string { return s.Text + strings.Join(s.Runs, "") }
	sheets := make([]sourceSheet, 0, len(book.Sheets))
	for _, sheet := range book.Sheets {
		var xmlSheet struct {
			Rows []struct {
				Number int `xml:"r,attr"`
				Cells  []struct {
					Ref   string     `xml:"r,attr"`
					Type  string     `xml:"t,attr"`
					Value string     `xml:"v"`
					Text  richString `xml:"is"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := read(targets[sheet.ID], &xmlSheet); err != nil {
			return nil, "", fmt.Errorf("%s: %w", sheet.Name, err)
		}
		state := sheet.State
		if state == "" {
			state = "visible"
		}
		dest := sourceSheet{Name: sheet.Name, Visibility: state}
		for _, row := range xmlSheet.Rows {
			var cells []string
			var numericCells map[int]bool
			for _, cell := range row.Cells {
				value := cell.Value
				switch cell.Type {
				case "s":
					index, err := strconv.Atoi(value)
					if err != nil || index < 0 || index >= len(shared.Entries) {
						return nil, "", fmt.Errorf("invalid shared string in %s!%s", sheet.Name, cell.Ref)
					}
					value = richText(shared.Entries[index])
				case "inlineStr":
					value = richText(cell.Text)
				}
				if value == "" {
					continue
				}
				column := 0
				for _, ch := range cell.Ref {
					if ch < 'A' || ch > 'Z' {
						break
					}
					column = column*26 + int(ch-'A') + 1
				}
				if column < 1 || column > 16384 {
					return nil, "", fmt.Errorf("invalid column reference in %s", sheet.Name)
				}
				for len(cells) < column {
					cells = append(cells, "")
				}
				cells[column-1] = value
				if strings.EqualFold(sheet.Name, "Players") && (cell.Type == "n" || cell.Type == "") {
					if numericCells == nil {
						numericCells = make(map[int]bool)
					}
					numericCells[column-1] = true
				}
			}
			if len(cells) > 0 {
				dest.Rows = append(dest.Rows, sourceRow{Number: row.Number, Cells: cells, NumericCells: numericCells})
			}
		}
		sheets = append(sheets, dest)
	}
	return sheets, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
