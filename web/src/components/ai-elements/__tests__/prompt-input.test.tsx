/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { StrictMode } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import {
  PromptInput,
  PromptInputAttachment,
  PromptInputAttachments,
  PromptInputProvider,
  PromptInputTextarea,
} from '../prompt-input'

afterEach(() => {
  vi.unstubAllGlobals()
})

test('a long unbroken prompt can wrap and is submitted unchanged with Enter', async () => {
  const text = 'long_prompt_without_spaces_'.repeat(20)
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  render(
    <PromptInput onSubmit={onSubmit}>
      <PromptInputTextarea aria-label='Prompt' />
    </PromptInput>
  )
  const input = screen.getByRole('textbox', { name: 'Prompt' })
  fireEvent.change(input, { target: { value: text } })
  expect(input).toHaveValue(text)
  expect(input).toHaveClass('break-all')
  await user.click(input)
  await user.keyboard('{Enter}')
  await waitFor(() =>
    expect(onSubmit).toHaveBeenCalledWith(
      { text, files: [] },
      expect.anything()
    )
  )
})

test('provider text keeps Shift+Enter and composition separate from submission', async () => {
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  render(
    <PromptInputProvider initialInput='first'>
      <PromptInput onSubmit={onSubmit}>
        <PromptInputTextarea aria-label='Prompt' />
      </PromptInput>
    </PromptInputProvider>
  )
  const input = screen.getByRole('textbox', { name: 'Prompt' })
  await user.click(input)
  await user.keyboard('{End}{Shift>}{Enter}{/Shift}second')
  expect(input).toHaveValue('first\nsecond')
  expect(onSubmit).not.toHaveBeenCalled()
  fireEvent.compositionStart(input)
  fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
  expect(onSubmit).not.toHaveBeenCalled()
  fireEvent.compositionEnd(input)
  await user.keyboard('{Enter}')
  await waitFor(() =>
    expect(onSubmit).toHaveBeenCalledWith(
      { text: 'first\nsecond', files: [] },
      expect.anything()
    )
  )
  await waitFor(() => expect(input).toHaveValue(''))
})

function renderAttachmentPrompt(mode: string) {
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL(file: File) {
        return `blob:${file.name}`
      }
      static revokeObjectURL() {}
    }
  )
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  const prompt = (
    <PromptInput onSubmit={onSubmit}>
      <PromptInputTextarea aria-label='Prompt' />
      <PromptInputAttachments>
        {(file) => <PromptInputAttachment data={file} />}
      </PromptInputAttachments>
    </PromptInput>
  )
  render(
    mode === 'provider' ? (
      <PromptInputProvider>{prompt}</PromptInputProvider>
    ) : (
      prompt
    )
  )
  fireEvent.change(screen.getByRole('textbox', { name: 'Prompt' }), {
    target: { value: 'retry me' },
  })
  return { onSubmit, user }
}

test.each(['local', 'provider'])(
  'a conversion failure preserves the %s prompt and attachment for retry',
  async (mode) => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockRejectedValue(new Error('blob unavailable'))
    )
    const { onSubmit, user } = renderAttachmentPrompt(mode)
    await user.upload(
      screen.getByLabelText('Upload files'),
      new File(['note'], 'note.txt', { type: 'text/plain' })
    )
    await user.click(screen.getByRole('textbox', { name: 'Prompt' }))
    await user.keyboard('{Enter}')
    await waitFor(() => expect(fetch).toHaveBeenCalledWith('blob:note.txt'))
    expect(onSubmit).not.toHaveBeenCalled()
    expect(screen.getByRole('textbox', { name: 'Prompt' })).toHaveValue(
      'retry me'
    )
    expect(screen.getByText('note.txt')).toBeInTheDocument()
  }
)

test.each(['local', 'provider'])(
  'an interrupted %s file read only submits the successful retry',
  async (mode) => {
    const file = new File(['note'], 'note.txt', { type: 'text/plain' })
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({ blob: async () => file })
    )
    const read = FileReader.prototype.readAsDataURL
    vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementationOnce(
      function (this: FileReader, blob: Blob) {
        read.call(this, blob)
        this.abort()
      }
    )
    const { onSubmit, user } = renderAttachmentPrompt(mode)
    await user.upload(screen.getByLabelText('Upload files'), file)
    const input = screen.getByRole('textbox', { name: 'Prompt' })
    await user.click(input)
    await user.keyboard('{Enter}')
    expect(onSubmit).not.toHaveBeenCalled()
    expect(input).toHaveValue('retry me')
    expect(screen.getByText('note.txt')).toBeInTheDocument()

    await user.keyboard('{Enter}')
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        {
          text: 'retry me',
          files: [
            {
              type: 'file',
              filename: 'note.txt',
              mediaType: 'text/plain',
              url: 'data:text/plain;base64,bm90ZQ==',
            },
          ],
        },
        expect.anything()
      )
    )
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(input).toHaveValue('')
  }
)

test.each(['local', 'provider'])(
  'a completed file conversion preserves newer %s text and attachments',
  async (mode) => {
    const file = new File(['note'], 'note.txt', { type: 'text/plain' })
    let finishRead!: () => void
    const blob = new Promise<Blob>((resolve) => {
      finishRead = () => resolve(file)
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ blob: () => blob }))
    const { onSubmit, user } = renderAttachmentPrompt(mode)
    await user.upload(screen.getByLabelText('Upload files'), file)
    const input = screen.getByRole('textbox', { name: 'Prompt' })
    await user.click(input)
    await user.keyboard('{Enter}')
    await user.clear(input)
    await user.type(input, 'new draft')
    await user.upload(
      screen.getByLabelText('Upload files'),
      new File(['second'], 'second.txt', { type: 'text/plain' })
    )
    finishRead()
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({ text: 'retry me' }),
        expect.anything()
      )
    )
    await waitFor(() =>
      expect(screen.queryByText('note.txt')).not.toBeInTheDocument()
    )
    expect(input).toHaveValue('new draft')
    expect(screen.getByText('second.txt')).toBeInTheDocument()
  }
)

test.each(['local', 'provider'])(
  '%s previews stay usable across uploads and release their URLs on removal or unmount',
  async (mode) => {
    const active = new Set<string>()
    let next = 0
    vi.stubGlobal(
      'URL',
      class extends URL {
        static createObjectURL() {
          const url = `blob:preview-${next++}`
          active.add(url)
          return url
        }
        static revokeObjectURL(url: string) {
          active.delete(url)
        }
      }
    )
    const user = userEvent.setup()
    const prompt = (
      <PromptInput onSubmit={vi.fn()}>
        <PromptInputTextarea aria-label='Prompt' />
        <PromptInputAttachments>
          {(file) => <PromptInputAttachment data={file} />}
        </PromptInputAttachments>
      </PromptInput>
    )
    const { unmount } = render(
      <StrictMode>
        {mode === 'provider' ? (
          <PromptInputProvider>{prompt}</PromptInputProvider>
        ) : (
          prompt
        )}
      </StrictMode>
    )
    const upload = screen.getByLabelText('Upload files')
    await user.upload(upload, new File(['a'], 'a.png', { type: 'image/png' }))
    await user.upload(upload, new File(['b'], 'b.png', { type: 'image/png' }))
    const first = screen.getByRole('img', { name: 'a.png' }).getAttribute('src')
    const second = screen
      .getByRole('img', { name: 'b.png' })
      .getAttribute('src')
    expect(active).toContain(first)
    expect(active).toContain(second)
    await user.click(screen.getByRole('textbox', { name: 'Prompt' }))
    await user.keyboard('{Backspace}')
    expect(active).toContain(first)
    expect(active).not.toContain(second)
    unmount()
    expect(active.size).toBe(0)
  }
)

test('Safari candidate confirmation after compositionend does not submit the prompt', () => {
  const onSubmit = vi.fn()
  render(
    <PromptInput onSubmit={onSubmit}>
      <PromptInputTextarea aria-label='Prompt' />
    </PromptInput>
  )
  const input = screen.getByRole('textbox', { name: 'Prompt' })
  fireEvent.change(input, { target: { value: '中文' } })
  fireEvent.compositionStart(input)
  fireEvent.compositionEnd(input)
  const requestSubmit = vi.spyOn(HTMLFormElement.prototype, 'requestSubmit')
  fireEvent.keyDown(input, { key: 'Enter', keyCode: 229, isComposing: false })
  expect(requestSubmit).not.toHaveBeenCalled()
  expect(input).toHaveValue('中文')
})
