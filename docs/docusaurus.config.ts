// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type * as Preset from '@docusaurus/preset-classic'
import type { Config } from '@docusaurus/types'
import { themes as prismThemes } from 'prism-react-renderer'

const githubEditBaseUrl =
    'https://github.com/dsx-ai-factory/remediation-orchestrator/edit/main/'

// The canonical Helm manuals published under /docs/deployment/helm/; the same
// inventory drives the generator (//docs:gen_helm_docs).
const helmDocuments = require('./helm_docs.json') as {
    source: string
    page: string
    title: string
}[]

const darkTheme = {
    ...prismThemes.dracula,
    styles: [
        ...prismThemes.dracula.styles,
        {
            types: ['atrule', 'attr-value', 'property'],
            style: { color: 'rgb(80, 250, 123)' },
        },
        {
            types: ['number', 'boolean', 'important'],
            style: { color: 'rgb(189, 147, 249)' },
        },
    ],
}

const docusynxPlugins: NonNullable<Config['plugins']> =
    process.env.DOCUSYNX_EXPORT === 'true'
        ? [
              [
                  require.resolve('docusaurus-plugin-docusynx'),
                  {
                      siteName: 'maestro',
                      rootDocumentId: 'page:index',
                      sourceBaseUrl:
                          'https://github.com/dsx-ai-factory/remediation-orchestrator',
                      sourceUrlTemplate:
                          'https://github.com/dsx-ai-factory/remediation-orchestrator/blob/{commit}/{path}',
                      sourceCommit: 'main',
                      sourcePathPrefix: 'docs',
                      strict: true,
                      // Helm pages use source conversion: rendered mode drops the
                      // line breaks inside code blocks and their languages.
                      renderedRoutePatterns: ['/docs/reference/api/**'],
                      sourcePathMappings: [
                          ...helmDocuments.map(function helmSource(document) {
                              return {
                                  routePattern: `/docs/deployment/helm/${document.page}/`,
                                  sourcePath: `helm/${document.source}`,
                              }
                          }),
                          {
                              routePattern: '/',
                              sourcePath: 'docs/src/pages/index.mdx',
                          },
                          {
                              routePattern: '/docs/category/operations/',
                              sourcePath: 'docs/docs/ops/_category_.json',
                          },
                          {
                              routePattern:
                                  '/.docusynx/category/docssidebar-deployment/',
                              sourcePath:
                                  'docs/docs/deployment/_category_.json',
                          },
                          {
                              routePattern:
                                  '/.docusynx/category/docssidebar-reference-rest-api/',
                              sourcePath: 'sdk/docserver/BUILD',
                          },
                          {
                              routePattern: '/docs/reference/api/**',
                              sourcePath: 'sdk/docserver/BUILD',
                          },
                          {
                              routePattern: '/docs/reference/starlark/**',
                              sourcePath:
                                  'docs/internal/starlarkreference/pages.go',
                          },
                      ],
                      componentHandlers: [
                          {
                              importSource: '@site/src/components/ComposeBlock',
                              exportName: 'default',
                              handler:
                                  require.resolve('./docusynx-handlers/compose-block'),
                          },
                          {
                              importSource:
                                  '@site/src/components/StarlarkReference',
                              exportName: 'StarlarkReference',
                              handler:
                                  require.resolve('./docusynx-handlers/starlark-reference'),
                          },
                      ],
                  },
              ],
          ]
        : []

const config: Config = {
    title: 'Remediation Orchestrator',
    tagline: 'Datacenter automation workflows',
    favicon: 'img/nvidia-favicon.ico',

    url: process.env.DOCS_SITE_URL ?? 'https://maestro.example.com',
    baseUrl: process.env.DOCS_BASE_URL ?? '/',
    trailingSlash: true,

    onBrokenLinks: 'throw',
    onBrokenMarkdownLinks: 'throw',

    markdown: {
        mermaid: true,
    },
    themes: [
        require.resolve('./nve-docusaurus-theme'),
        '@docusaurus/theme-mermaid',
        'docusaurus-theme-openapi-docs',
    ],

    i18n: {
        defaultLocale: 'en',
        locales: ['en'],
    },

    plugins: [
        'docusaurus-plugin-sass',
        'docusaurus-plugin-pagefind',
        './plugins/starlark-reference-data',
        ...docusynxPlugins,
        function openapiFixes() {
            return {
                name: 'openapi-fixes',
                configureWebpack() {
                    return {
                        resolve: {
                            fallback: {
                                string_decoder: false,
                                url: false,
                            },
                        },
                        module: {
                            rules: [
                                {
                                    test: /\.ya?ml$/,
                                    resourceQuery: /^\?raw$/,
                                    type: 'asset/source',
                                },
                                {
                                    test: /\.js$/,
                                    include: /docusaurus.*openapi-docs/,
                                    enforce: 'post',
                                    use: [
                                        {
                                            loader: require.resolve('./fix-cjs-helpers.js'),
                                        },
                                    ],
                                },
                            ],
                        },
                    }
                },
            }
        },
        function contentHashFix() {
            return {
                name: 'content-hash-fix',
                configureWebpack() {
                    return {
                        optimization: {
                            // realContentHash rewrites every occurrence of each
                            // asset's interim hash in every asset. Long digit
                            // runs in bundled code can contain an interim
                            // hash, and the rewrite then corrupts the code.
                            realContentHash: false,
                        },
                    }
                },
            }
        },
        [
            'docusaurus-plugin-openapi-docs',
            {
                id: 'maestro-api',
                docsPluginId: 'classic',
                config: {
                    maestro: {
                        specPath: 'static/swagger.json',
                        outputDir: 'docs/reference/api',
                        hideSendButton: true,
                        sidebarOptions: {
                            groupPathsBy: 'tag',
                        },
                    },
                },
            },
        ],
    ],

    presets: [
        [
            'classic',
            {
                docs: {
                    sidebarPath: './sidebars.ts',
                    docItemComponent: '@theme/ApiItem',
                    editUrl: function editUrl({ docPath }) {
                        if (docPath.startsWith('deployment/helm/')) {
                            const page = docPath
                                .slice('deployment/helm/'.length)
                                .replace(/\.md$/, '')
                            const document = helmDocuments.find(
                                function canonicalDocument(entry) {
                                    return entry.page === page
                                }
                            )
                            if (!document) {
                                throw new Error(
                                    `Missing canonical Helm document for ${docPath}`
                                )
                            }
                            return `${githubEditBaseUrl}helm/${document.source}`
                        }
                        if (docPath.startsWith('reference/api/')) {
                            return undefined
                        }

                        return `${githubEditBaseUrl}docs/docs/${docPath}`
                    },
                    sidebarItemsGenerator: async function sidebarItemsGenerator(
                        args
                    ) {
                        const sidebarItems =
                            await args.defaultSidebarItemsGenerator(args)

                        return sidebarItems.map(
                            function labelReferenceCategory(item) {
                                if (
                                    item.type !== 'category' ||
                                    item.label !== 'Reference'
                                ) {
                                    return item
                                }

                                return {
                                    ...item,
                                    items: item.items.map(
                                        function labelApiCategory(
                                            referenceItem
                                        ) {
                                            if (
                                                referenceItem.type !==
                                                    'category' ||
                                                referenceItem.label !== 'api'
                                            ) {
                                                return referenceItem
                                            }

                                            return {
                                                ...referenceItem,
                                                label: 'Rest API',
                                            }
                                        }
                                    ),
                                }
                            }
                        )
                    },
                },
                blog: false,
                theme: {
                    customCss: './src/css/custom.css',
                },
            } satisfies Preset.Options,
        ],
    ],

    themeConfig: {
        navbar: {
            title: 'Remediation Orchestrator',
            items: [
                {
                    type: 'doc',
                    docId: 'getting-started/index',
                    position: 'left',
                    label: 'Docs',
                },
                {
                    type: 'doc',
                    docId: 'concepts/index',
                    position: 'left',
                    label: 'Concepts',
                },
                {
                    type: 'doc',
                    docId: 'reference/index',
                    position: 'left',
                    label: 'Reference',
                },
                {
                    href: 'https://github.com/dsx-ai-factory/remediation-orchestrator',
                    position: 'right',
                    label: 'GitHub',
                },
                {
                    href: 'https://github.com/dsx-ai-factory/remediation-orchestrator/tree/main/docs',
                    position: 'right',
                    label: 'Docs Source',
                },
            ],
        },
        prism: {
            theme: prismThemes.github,
            darkTheme,
        },
    } satisfies Preset.ThemeConfig,
}

export default config
