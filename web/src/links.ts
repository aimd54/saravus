// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

/** Whether a link to another tool may be shown: an absolute address without
 *  a user, over https, or over http to this machine. */
export function opens(address: string): boolean {
  if (!URL.canParse(address)) return false;
  const u = new URL(address);
  if (u.username !== '' || u.password !== '') return false;
  const here = u.hostname === 'localhost' || u.hostname === '[::1]' || /^127(\.\d+){3}$/.test(u.hostname);
  return u.protocol === 'https:' || (u.protocol === 'http:' && here);
}
