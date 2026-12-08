// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
import React from 'react';
import type { AppProps } from 'next/app';
import Head from 'next/head';

const GLOBAL_CSS = `
  *, *::before, *::after { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; background-color: #0B0F19; }
  body { -webkit-font-smoothing: antialiased; text-rendering: optimizeLegibility; }
  ::selection { background: rgba(0, 168, 107, 0.35); }
  textarea:focus, button:focus-visible {
    outline: 2px solid #00A86B;
    outline-offset: 1px;
  }
  @media (prefers-reduced-motion: reduce) {
    * { transition: none !important; animation: none !important; }
  }
`;

export default function App({ Component, pageProps }: AppProps) {
  return (
    <>
      <Head>
        <title>DLP Guardrail for Kubernetes — Live Demo</title>
        <meta name="viewport" content="width=device-width, initial-scale=1" />
        <meta name="color-scheme" content="dark" />
        <meta name="robots" content="noindex, nofollow" />
      </Head>
      <style dangerouslySetInnerHTML={{ __html: GLOBAL_CSS }} />
      <Component {...pageProps} />
    </>
  );
}
