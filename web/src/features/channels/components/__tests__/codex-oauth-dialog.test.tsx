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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { CodexOAuthDialog } from '../dialogs/codex-oauth-dialog'

const START_URL = '/api/channel/codex/oauth/start'
const EXCHANGE_URL = '/api/channel/codex/oauth/exchange'
const AUTH_URL =
  'https://auth.openai.com/oauth/authorize?client_id=c&redirect_uri=http%3A%2F%2Flocalhost%3A1455%2Fauth%2Fcallback&state=s'
const PROXY = 'http://127.0.0.1:7890'
const CALLBACK = 'http://localhost:1455/auth/callback?code=code-1&state=s'

/** Replies in order for each URL; a reply with success false is an API error. */
function mockServer(replies: Record<string, unknown[]>) {
  return vi.spyOn(api, 'post').mockImplementation(async (url: string) => {
    const reply = replies[url]?.shift()
    if (reply === undefined) throw new Error(`Unexpected POST ${url}`)
    return { data: reply }
  })
}

function ok(data: unknown) {
  return { success: true, message: '', data }
}

function started(flow: string) {
  return ok({ flow, auth_url: AUTH_URL, expires_at: 1_900_000_000 })
}

function renderDialog() {
  const onOpenChange = vi.fn()
  const onSuccess = vi.fn()
  render(
    <CodexOAuthDialog
      open
      onOpenChange={onOpenChange}
      proxy={PROXY}
      onSuccess={onSuccess}
    />
  )
  return { onOpenChange, onSuccess }
}

test('a pasted callback returns the credential and fills the channel key', async () => {
  const post = mockServer({
    [START_URL]: [started('flow-1')],
    [EXCHANGE_URL]: [
      ok({
        key: '{"type":"codex"}',
        email: 'user@example.com',
        account_id: 'acct-1',
        expires_at: 1_900_000_000,
      }),
    ],
  })
  const user = userEvent.setup()
  const { onSuccess } = renderDialog()

  const dialog = await screen.findByRole('dialog', { name: 'Log in to Codex' })
  expect(
    await within(dialog).findByRole('link', { name: 'Open sign-in page' })
  ).toHaveAttribute('href', AUTH_URL)
  expect(post).toHaveBeenCalledWith(
    START_URL,
    { proxy: PROXY },
    expect.anything()
  )

  await user.type(
    within(dialog).getByRole('textbox', { name: 'Address after sign-in *' }),
    CALLBACK
  )
  await user.click(within(dialog).getByRole('button', { name: 'Continue' }))

  expect(await within(dialog).findByText('Logged in')).toBeVisible()
  expect(within(dialog).getByText('user@example.com')).toBeVisible()
  expect(within(dialog).getByText('Account ID: acct-1')).toBeVisible()
  expect(post).toHaveBeenLastCalledWith(
    EXCHANGE_URL,
    { flow: 'flow-1', callback_url: CALLBACK },
    expect.anything()
  )
  expect(onSuccess).toHaveBeenCalledTimes(1)
  expect(onSuccess).toHaveBeenCalledWith(
    expect.objectContaining({ key: '{"type":"codex"}' })
  )
})

test('a failed exchange can only be followed by a new sign-in', async () => {
  const rejected = 'Codex sign-in failed. Please try again'
  const post = mockServer({
    [START_URL]: [started('flow-1'), started('flow-2')],
    [EXCHANGE_URL]: [
      { success: false, message: rejected, message_key: rejected },
    ],
  })
  const user = userEvent.setup()
  renderDialog()

  const dialog = await screen.findByRole('dialog')
  await user.type(
    await within(dialog).findByRole('textbox', {
      name: 'Address after sign-in *',
    }),
    CALLBACK
  )
  await user.click(within(dialog).getByRole('button', { name: 'Continue' }))

  const alert = await within(dialog).findByRole('alert')
  expect(within(alert).getByText(rejected)).toBeVisible()
  expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
  expect(
    within(dialog).queryByRole('button', { name: 'Continue' })
  ).not.toBeInTheDocument()

  await user.click(within(alert).getByRole('button', { name: 'Start again' }))
  expect(
    await within(dialog).findByRole('textbox', {
      name: 'Address after sign-in *',
    })
  ).toBeVisible()
  expect(post).toHaveBeenCalledTimes(3)
  expect(post).toHaveBeenLastCalledWith(
    START_URL,
    { proxy: PROXY },
    expect.anything()
  )
})
