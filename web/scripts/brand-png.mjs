// Draws the PNGs of the mark, src/brand/mark-<size>.png, from src/brand/mark.svg
// with the Chromium of Playwright: 32 for the tab of a browser that takes no
// SVG icon, 192 for a phone's home screen, 512 for wherever a larger picture
// is asked for. It also draws docs/images/social-preview.png, the picture
// GitHub shows for a link to the repository: the logo and what pco is, at
// 1280 by 640. Run it with npm run brand after the logo changed.

import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

import { chromium } from '@playwright/test'

const brand = fileURLToPath(new URL('../src/brand/', import.meta.url))
export const sizes = [32, 192, 512]

const preview = fileURLToPath(new URL('../../docs/images/social-preview.png', import.meta.url))
const svg = readFileSync(`${brand}mark.svg`, 'utf8')
const logo = readFileSync(`${brand}logo-light.svg`, 'utf8')
const browser = await chromium.launch()
try {
  for (const size of sizes) {
    const page = await browser.newPage({ viewport: { width: size, height: size } })
    await page.setContent(`<style>html,body{margin:0}svg{display:block;width:${size}px;height:${size}px}</style>${svg}`)
    await page.screenshot({ path: `${brand}mark-${size}.png`, omitBackground: true })
    await page.close()
  }
  const page = await browser.newPage({ viewport: { width: 1280, height: 640 } })
  await page.setContent(
    '<style>html,body{margin:0;height:100%}' +
      'body{display:flex;flex-direction:column;align-items:center;justify-content:center;gap:44px;' +
      'background:#f3f4f6;color:#3d4450;font:500 44px/1.2 system-ui,-apple-system,"Segoe UI",Helvetica,Arial,sans-serif}' +
      'svg{display:block;width:528px;height:192px}</style>' +
      `${logo}<p style="margin:0">A Cloudflare Tunnel operator for Proxmox VE</p>`,
  )
  await page.screenshot({ path: preview })
  await page.close()
} finally {
  await browser.close()
}
