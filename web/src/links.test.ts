// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, it } from 'vitest';
import { opens } from './links';

it.each([
  'https://airflow.internal/dags/daily%2Frevenue', 'https://flink.internal/#/job/running/ab/overview', 'HTTPS://tool.internal:8443',
  'http://localhost:8080/x', 'http://127.0.0.1/x', 'http://127.1.2.3:80/x', 'http://[::1]:8080/x',
  'https://10.0.0.5/x', 'https://[::ffff:127.0.0.1]/x', 'https://tool1.internal2/x', 'https://1.tool/x',
])('opens %s', (url) => expect(opens(url)).toBe(true));

it.each([
  'javascript:alert(1)', 'JavaScript:alert(1)', ' javascript:alert(1)', 'java\nscript:alert(1)', 'javascript://tool.internal/%0Aalert(1)',
  'data:text/html,<script>alert(1)</script>', 'vbscript:x', 'file:///etc/passwd', 'blob:https://tool.internal/x', 'ftp://tool.internal/',
  'http://tool.internal/', 'http://127.0.0.1.evil.example/', 'http://localhost.evil.example/', 'https://user:password@tool.internal/', 'https://user@tool.internal/',
  'https://999.1.1.1/x', 'https://1.2.3.4.5/x', 'https://tool.1/x', 'https://tool.0x/x', 'http://[::ffff:127.0.0.1]/x',
  '//tool.internal/', '/dags/x', 'x', '',
])('refuses %j', (url) => expect(opens(url)).toBe(false));
