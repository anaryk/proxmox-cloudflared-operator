// Draws the PNGs of the mark, src/brand/mark-<size>.png, from src/brand/mark.svg
// with the Chromium of Playwright: 32 for the tab of a browser that takes no
// SVG icon, 192 for a phone's home screen, 512 for wherever a larger picture
// is asked for. Run it with npm run brand after mark.svg changed.

import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

import { chromium } from '@playwright/test'

const brand = fileURLToPath(new URL('../src/brand/', import.meta.url))
export const sizes = [32, 192, 512]

const svg = readFileSync(`${brand}mark.svg`, 'utf8')
const browser = await chromium.launch()
try {
  for (const size of sizes) {
    const page = await browser.newPage({ viewport: { width: size, height: size } })
    await page.setContent(`<style>html,body{margin:0}svg{display:block;width:${size}px;height:${size}px}</style>${svg}`)
    await page.screenshot({ path: `${brand}mark-${size}.png`, omitBackground: true })
    await page.close()
  }
} finally {
  await browser.close()
}
