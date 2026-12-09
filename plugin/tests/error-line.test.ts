import { expect, test } from 'claude-code/testing'
import { firstErrorLine } from '../hooks/register.js'

// A failed `pad` call is reported by the line that says why it failed, not by
// a warning printed above it.

test('leading Warning lines are skipped for the error under them', () => {
  const r = { exitCode: 1, stdout: '', stderr: 'Warning: something minor\n\nError: the real reason\nmore detail\n' }
  expect(firstErrorLine(r, 'pad failed')).toBe('Error: the real reason')
})

test('the first line is used when it is not a warning', () => {
  const r = { exitCode: 1, stdout: '', stderr: 'Error loading config: PAD_DATA_DIR must be an absolute path\nWarning: later\n' }
  expect(firstErrorLine(r, 'pad failed')).toBe('Error loading config: PAD_DATA_DIR must be an absolute path')
})

test('stderr of only warnings is used whole', () => {
  const r = { exitCode: 1, stdout: 'ignored', stderr: 'Warning: one\nWarning: two\n' }
  expect(firstErrorLine(r, 'pad failed')).toBe('Warning: one\nWarning: two')
})

test('stdout, then the fallback, when stderr is empty', () => {
  expect(firstErrorLine({ exitCode: 1, stdout: 'Error: from stdout\n', stderr: '' }, 'pad failed')).toBe('Error: from stdout')
  expect(firstErrorLine({ exitCode: 1, stdout: '', stderr: '  \n' }, 'pad failed')).toBe('pad failed')
})
