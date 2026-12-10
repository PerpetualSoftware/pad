#!/usr/bin/env python3
"""Writes web/e2e/fixtures/sheets/openpyxl.xlsx with openpyxl (an independent
XLSX writer), using only openpyxl's own API. The bytes are openpyxl's: nothing
here edits the archive afterwards. See ORIGIN.md beside this file.

What it writes (all synthetic):
  Ledger   visible, first. A header row and ten data rows: string cells, two
           date columns (a custom and a built-in date number format), a Total
           formula column (=B*C), one cell holding "Known openpyxl cell", and
           a merged range A14:D14 whose top-left cell holds
           "Merged openpyxl note".
  Archive  hidden, holds "Hidden openpyxl cell".
  Vault    very hidden.
  Chart    a chart sheet holding a bar chart over the Ledger data.

openpyxl writes no cached value for a formula: each formula cell is an <f>
element followed by an empty <v/>. The reader tests on this file assert that
the preview shows such a cell as empty.

Written with openpyxl 3.1.5. Rerun from the repository root:

  python3 -m venv /some/venv && /some/venv/bin/pip install openpyxl==3.1.5
  /some/venv/bin/python web/e2e/fixtures/sheets/generate_openpyxl.py

openpyxl 3.1 writes every string cell inline (t="inlineStr"), so the archive
has no xl/sharedStrings.xml.

To make a rerun write the same bytes, the document properties are pinned to a
constant date (wb.save would stamp "modified" with the time of the run, so this
calls openpyxl's ExcelWriter directly) and the zip entries carry a fixed
timestamp (a ZipFile subclass that only sets the entry date). The XML is
openpyxl's, untouched.
"""
import zipfile
from datetime import datetime
from pathlib import Path

import openpyxl
from openpyxl.chart import BarChart, Reference
from openpyxl.writer.excel import ExcelWriter

OUT = Path(__file__).resolve().parent / "openpyxl.xlsx"
FIXED = datetime(2024, 1, 15, 12, 0, 0)

wb = openpyxl.Workbook()
wb.properties.creator = "fixture generator"
wb.properties.created = FIXED
wb.properties.modified = FIXED

ledger = wb.active
ledger.title = "Ledger"
ledger.append(["Item", "Qty", "Price", "Total", "Shipped", "Note", "Due"])

items = ["Anvil", "Bolt", "Clamp", "Dowel", "Eyelet", "Flange", "Gasket", "Hinge", "Insert", "Joist"]
for i, name in enumerate(items):
    row = i + 2
    ledger.append([
        name,
        i + 3,
        round(1.25 * (i + 1), 2),
        f"=B{row}*C{row}",
        datetime(2024, 3, 1 + i),
        "Known openpyxl cell" if i == 4 else f"Line {i + 1}",
        datetime(2024, 4, 1 + i),
    ])
    # A custom date format (openpyxl writes it as numFmtId 165) and a built-in one (id 14).
    ledger.cell(row=row, column=5).number_format = "yyyy-mm-dd"
    ledger.cell(row=row, column=7).number_format = "mm-dd-yy"

ledger["A14"] = "Merged openpyxl note"
ledger.merge_cells("A14:D14")

archive = wb.create_sheet("Archive")
archive["A1"] = "Hidden openpyxl cell"
archive.sheet_state = "hidden"

vault = wb.create_sheet("Vault")
vault["A1"] = "Vault cell"
vault.sheet_state = "veryHidden"

chart = BarChart()
chart.title = "Quantity"
chart.add_data(Reference(ledger, min_col=2, min_row=1, max_row=11), titles_from_data=True)
chart.set_categories(Reference(ledger, min_col=1, min_row=2, max_row=11))
chartsheet = wb.create_chartsheet("Chart")
chartsheet.add_chart(chart)


class FixedTimeZip(zipfile.ZipFile):
    """ZipFile whose entries get a constant timestamp."""

    def writestr(self, zinfo_or_arcname, data, *args, **kwargs):
        if isinstance(zinfo_or_arcname, str):
            info = zipfile.ZipInfo(zinfo_or_arcname, date_time=(2024, 1, 15, 12, 0, 0))
            info.compress_type = self.compression
            info.external_attr = 0o600 << 16
            zinfo_or_arcname = info
        super().writestr(zinfo_or_arcname, data, *args, **kwargs)

    def write(self, filename, arcname=None, *args, **kwargs):
        # openpyxl hands worksheet parts over as temporary files.
        with open(filename, "rb") as handle:
            self.writestr(arcname or str(filename), handle.read())


package = FixedTimeZip(OUT, "w", zipfile.ZIP_DEFLATED, allowZip64=True)
ExcelWriter(wb, package).save()
print(f"wrote {OUT}")
