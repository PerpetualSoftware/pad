# Spreadsheet fixtures: origin

Generated, not saved by a spreadsheet application. `generate.mjs` beside this
note writes all three files with its own small zip writer and `node:zlib`
deflate, in a fixed entry order with fixed timestamps, so a rerun writes the
same bytes. Regenerate with `node web/e2e/fixtures/sheets/generate.mjs`. They
are used by `web/e2e/attachment-sheet-preview.spec.ts`.

| file | what it exercises | bytes | sha256 |
|---|---|---|---|
| `two-sheets.xlsx` | `Summary` (81 rows by 6 columns, a formula column with cached values, a custom number format and a built-in date format), `Details` (hidden) and `Internal` (very hidden, omitted from the preview) | 6255 | 47a1fa0795a5db8cbbecaf551c82dbdf2827eacccf86ede7208c91cdb3011f4d |
| `two-sheets.ods` | `Inventory` (31 rows, a `table:formula` column with cached values) and `Notes` | 1894 | 746c9bab1a0edb6c61860809ee690cdb8bd2cdaa5dffe6ddf4f8ec2599099c12 |
| `legacy.xls` | not a workbook: the 8-byte CFB signature that starts a legacy `.xls`, then zeros, which the server stores as `application/vnd.ms-excel`. The preview does not claim that type, so the viewer shows its download fallback | 4096 | 850d7d9215f5a29e88284763b10335109b07dc089b9cab56099d05e51e5fbf19 |

What these do not cover: files written by Excel, LibreOffice or another
spreadsheet application, with their shared-string tables, styles and extension
parts. The readers' unit tests (`web/src/lib/attachments/sheets/`) build their
archives in-test and cover those structures part by part.
