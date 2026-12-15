import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import type { Plugin } from 'vite'
import { defineConfig, type DefaultTheme } from 'vitepress'

import { markdown } from './markdown/options.ts'
import { escapeHtml, titleOf } from './markdown/title.mjs'

const repository = 'https://github.com/anaryk/proxmox-cloudflared-operator'
// Vite names every file with a /, on Windows too.
const docs = fileURLToPath(new URL('../../docs/', import.meta.url)).replaceAll('\\', '/')

// The sections of the navigation, in order, and what each holds: a page of
// docs/ by its file name, a heading of a page, or a directory, whose pages
// follow in the order of their titles, under its index.md when it has one.
// Only what exists is listed, so a planned page appears once it is written.
// A page in docs/ that no section names stops the build.
type Entry = string | { page: string; heading: string; text: string }

const sections: { text: string; entries: Entry[] }[] = [
  { text: 'Start', entries: ['index.md', 'quickstart.md', 'cloudflare-token.md', 'use-cases/'] },
  { text: 'Guides', entries: ['guides/'] },
  {
    text: 'Concepts',
    entries: ['architecture.md', 'annotations.md', 'identity.md', 'profiles.md', 'security.md', 'networking.md'],
  },
  { text: 'Web interface', entries: ['web-ui.md'] },
  { text: 'Operations', entries: ['operations.md', 'troubleshooting.md', 'uninstall.md', 'appliance.md'] },
  {
    text: 'Reference',
    entries: [
      'cli/',
      'settings.md',
      'files.md',
      'problems.md',
      { page: 'annotations.md', heading: 'the-grammar', text: 'Annotation grammar' },
      'api.md',
      'glossary.md',
      'faq.md',
    ],
  },
  { text: 'Project', entries: ['development.md'] },
]

function title(page: string): string {
  const name = titleOf(readFileSync(docs + page, 'utf8'))
  if (name === undefined) throw new Error(`docs/${page} has no title: its first line should be "# " and the title`)
  return name
}

function link(page: string): string {
  return '/' + page.replace(/(^|\/)index\.md$/, '$1').replace(/\.md$/, '')
}

function pagesOf(dir: string): string[] {
  if (!existsSync(docs + dir)) return []
  return readdirSync(docs + dir)
    .filter((name) => name.endsWith('.md') && !name.startsWith('.'))
    .map((name) => dir + name)
}

function byTitle(pages: string[]): DefaultTheme.SidebarItem[] {
  return pages
    .map((page) => ({ page, name: title(page) }))
    .sort((a, b) => a.name.localeCompare(b.name, 'en'))
    .map(({ page, name }) => ({ text: escapeHtml(name), link: link(page) }))
}

function items(entries: Entry[], listed: Set<string>): DefaultTheme.SidebarItem[] {
  const out: DefaultTheme.SidebarItem[] = []
  for (const entry of entries) {
    if (typeof entry !== 'string') {
      if (existsSync(docs + entry.page)) out.push({ text: entry.text, link: `${link(entry.page)}#${entry.heading}` })
      continue
    }
    if (!entry.endsWith('/')) {
      if (existsSync(docs + entry)) {
        listed.add(entry)
        out.push({ text: escapeHtml(title(entry)), link: link(entry) })
      }
      continue
    }
    const pages = pagesOf(entry)
    pages.forEach((page) => listed.add(page))
    const index = entry + 'index.md'
    if (!pages.includes(index)) {
      out.push(...byTitle(pages))
      continue
    }
    out.push({
      text: escapeHtml(title(index)),
      link: link(index),
      collapsed: true,
      items: byTitle(pages.filter((page) => page !== index)),
    })
  }
  return out
}

function navigation(): { sidebar: DefaultTheme.SidebarItem[]; nav: DefaultTheme.NavItem[] } {
  const listed = new Set<string>()
  const sidebar = sections
    .map((section) => ({ text: section.text, items: items(section.entries, listed) }))
    .filter((section) => section.items.length > 0)

  const onDisk = readdirSync(docs, { withFileTypes: true }).flatMap((entry) => {
    if (entry.name.startsWith('.')) return []
    if (entry.isFile()) return entry.name.endsWith('.md') ? [entry.name] : []
    return entry.isDirectory() ? pagesOf(entry.name + '/') : []
  })
  const unlisted = onDisk.filter((page) => !listed.has(page))
  if (unlisted.length > 0) {
    throw new Error(
      `no section of the navigation names ${unlisted.map((page) => 'docs/' + page).join(', ')}: ` +
        'add it to sections in site/.vitepress/config.mts',
    )
  }

  const nav = sidebar
    .filter((section) => section.text !== 'Start' && section.text !== 'Project')
    .map((section) => ({ text: section.text, link: section.items[0].link! }))
  return { sidebar, nav: [{ text: 'Quickstart', link: '/quickstart' }, ...nav] }
}

const { sidebar, nav } = navigation()

// The pages live in docs/, beside site/ and not in it, and a package that a
// compiled page imports, such as vue, would be looked for in docs/ and above,
// where there is no node_modules. It is looked for from here instead.
function packagesOfSite(): Plugin {
  const here = fileURLToPath(import.meta.url)
  return {
    name: 'pco:packages-of-site',
    enforce: 'pre',
    resolveId(id, importer, options) {
      if (!importer?.startsWith(docs) || /^[./\0]/.test(id)) return null
      return this.resolve(id, here, { ...options, skipSelf: true })
    },
  }
}

// The mark of pco, web/src/brand/mark.svg, as a data: URL: the tile is the
// same teal in both themes.
const mark =
  'data:image/svg+xml,' + encodeURIComponent(readFileSync(new URL('../../web/src/brand/mark.svg', import.meta.url), 'utf8'))

const siteURL = 'https://anaryk.github.io/proxmox-cloudflared-operator/'
// The picture of a link to the site: the logo and what pco is, 1280 by 640.
const socialPreview = 'https://raw.githubusercontent.com/anaryk/proxmox-cloudflared-operator/main/docs/images/social-preview.png'
const site = {
  description:
    'pco publishes the virtual machines and containers of Proxmox VE through Cloudflare Tunnel with cloudflared: tag a guest, list its hostnames, and pco keeps the tunnel and DNS in line.',
}

export default defineConfig({
  lang: 'en-GB',
  title: 'pco',
  description: site.description,
  base: '/proxmox-cloudflared-operator/',
  srcDir: '../docs',
  cleanUrls: true,
  sitemap: { hostname: siteURL },
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: mark }],
    ['meta', { name: 'keywords', content: 'Proxmox VE, Cloudflare Tunnel, cloudflared, operator, zero trust, homelab, self-hosted, LXC, DNS' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:site_name', content: 'pco' }],
    ['meta', { property: 'og:image', content: socialPreview }],
    ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
    ['meta', { name: 'twitter:image', content: socialPreview }],
  ],
  // The title and description of each page, and its address, for the cards of links and for search engines.
  transformPageData(page) {
    const url = siteURL + page.relativePath.replace(/(^|\/)index\.md$/, '$1').replace(/\.md$/, '')
    page.frontmatter.head ??= []
    page.frontmatter.head.push(
      ['link', { rel: 'canonical', href: url }],
      ['meta', { property: 'og:url', content: url }],
      ['meta', { property: 'og:title', content: page.title ? `${page.title} | pco` : 'pco' }],
      ['meta', { property: 'og:description', content: page.description || site.description }],
    )
  },

  markdown,

  vite: {
    plugins: [packagesOfSite()],
    // Mermaid comes in chunks that a page loads only when it has a diagram of
    // their kind; the largest is the ELK layout, about 1.4 MB.
    build: { chunkSizeWarningLimit: 1600 },
  },

  themeConfig: {
    logo: { light: mark, dark: mark, alt: '' },
    nav,
    sidebar,
    outline: { level: [2, 3], label: 'On this page' },
    search: { provider: 'local' },
    socialLinks: [{ icon: 'github', link: repository }],
  },
})
