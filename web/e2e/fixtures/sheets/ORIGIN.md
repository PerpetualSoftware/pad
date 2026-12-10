# Spreadsheet fixtures: origin

Generated, not saved by a spreadsheet application. `generate.mjs` beside this
note writes three of the files with its own small zip writer and `node:zlib`
deflate, in a fixed entry order with fixed timestamps, so a rerun writes the
same bytes. Regenerate with `node web/e2e/fixtures/sheets/generate.mjs`.
`openpyxl.xlsx` is written by a different writer, openpyxl 3.1.5, through
`generate_openpyxl.py` (header comment: how to rerun). They are used by
`web/e2e/attachment-sheet-preview.spec.ts`; `openpyxl.xlsx` is also read by
`web/src/lib/attachments/sheets/openpyxl.test.ts`.

| file | what it exercises | bytes | sha256 |
|---|---|---|---|
| `two-sheets.xlsx` | `Summary` (81 rows by 6 columns, a formula column with cached values, a custom number format and a built-in date format), `Details` (hidden) and `Internal` (very hidden, omitted from the preview) | 6255 | 47a1fa0795a5db8cbbecaf551c82dbdf2827eacccf86ede7208c91cdb3011f4d |
| `openpyxl.xlsx` | written by openpyxl, not by our zip writer: `Ledger` (14 rows by 7 columns; strings stored inline, since openpyxl 3.1 writes no shared-string table; a `Total` formula column that is an `<f>` with an empty `<v>`, so no cached value; a custom date format (`Shipped`) and a built-in one (`Due`); a merged range `A14:D14`), `Archive` (hidden), `Vault` (very hidden) and a chart sheet | 8363 | 1c98d4deedb25bf7358df64baf53da9b6cf6b4ce39c381e3c19be3132f5b2238 |
| `two-sheets.ods` | `Inventory` (31 rows, a `table:formula` column with cached values) and `Notes` | 1894 | 746c9bab1a0edb6c61860809ee690cdb8bd2cdaa5dffe6ddf4f8ec2599099c12 |
| `legacy.xls` | not a workbook: the 8-byte CFB signature that starts a legacy `.xls`, then zeros, which the server stores as `application/vnd.ms-excel`. The preview does not claim that type, so the viewer shows its download fallback | 4096 | 850d7d9215f5a29e88284763b10335109b07dc089b9cab56099d05e51e5fbf19 |

What these do not cover: files saved by Excel, LibreOffice or Numbers, with
their shared-string tables, styles and extension parts. `openpyxl.xlsx` gives
the XLSX reader one archive from a writer other than ours, but openpyxl is a
library, not a spreadsheet application, and its choices (inline strings, no
cached formula values) differ from those applications'. The readers' unit
tests (`web/src/lib/attachments/sheets/`) build their archives in-test and
cover those structures part by part.
