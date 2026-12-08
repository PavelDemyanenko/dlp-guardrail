// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
//
// Next.js маршрутизирует API-роуты только из pages/api/, а каноническое дерево
// репозитория (AGENTS.md §2) предписывает хранить логику в web/api/demo-proxy.ts.
// Этот файл — тонкий ре-экспорт, который связывает два требования.
export { default } from '../../api/demo-proxy';
