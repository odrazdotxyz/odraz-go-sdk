// Plays the user's part of Nextcloud's Login Flow v2 in a headless Chromium: opens the login address, signs in and
// presses "Grant access". Used by TestRealLoginFlowGrant (vendors/nextcloud), which skips without it.
//
//   ODRAZ_TEST_PLAYWRIGHT=/path/to/node_modules/@playwright/test/index.mjs \
//   LOGIN_URL=... LOGIN_USER=... LOGIN_PASSWORD=... node testenv/nextcloud/grant-login.mjs
//
// Any Playwright with a Chromium will do: the one in ../odraz-ui works. The credentials come in the environment,
// not the arguments, so they do not show in the process list.
import { pathToFileURL } from 'node:url'

const need = (n) => {
  if (!process.env[n]) throw new Error(`${n} is not set`)
  return process.env[n]
}
const { chromium } = await import(pathToFileURL(need('ODRAZ_TEST_PLAYWRIGHT')).href)
const browser = await chromium.launch()
try {
  const page = await browser.newPage()
  await page.goto(need('LOGIN_URL'))
  await page.getByRole('button', { name: 'Log in', exact: true }).click() // the landing step of the flow
  await page.locator('input[name=user]').fill(need('LOGIN_USER'))
  await page.locator('input[type=password]').fill(need('LOGIN_PASSWORD'))
  await page.getByRole('button', { name: /^Log in/ }).first().click()
  await page.getByRole('button', { name: 'Grant access' }).click()
  await page.getByRole('heading', { name: 'Account connected' }).waitFor({ timeout: 30_000 })
} finally {
  await browser.close()
}
