import { request as httpRequest } from 'node:http';
import { request as httpsRequest } from 'node:https';
import type { PageConfigAnswer } from '../app/tenant/api-config-source';

const TIMEOUT_MS = 3_000;
/** The api bounds a config at 64 KiB; anything far past that is not an answer to keep. */
const MAX_BYTES = 256 * 1024;

/** Server side read of the api's page config, with the tenant's domain as the Host header. */
export function pageConfigTransport(apiOrigin: string | undefined): (host: string) => Promise<PageConfigAnswer> {
  if (!apiOrigin) return () => Promise.reject(new Error('API_ORIGIN is not set'));
  const url = new URL('/v1/page-config', apiOrigin);
  const send = url.protocol === 'https:' ? httpsRequest : httpRequest;
  return (host) =>
    new Promise((resolve, reject) => {
      // fetch does not let a caller set Host.
      const req = send(url, { headers: { host }, signal: AbortSignal.timeout(TIMEOUT_MS) }, (res) => {
        const chunks: Buffer[] = [];
        let size = 0;
        res.on('data', (chunk: Buffer) => {
          size += chunk.length;
          if (size > MAX_BYTES) req.destroy(new Error('page config answer is too large'));
          else chunks.push(chunk);
        });
        res.on('error', reject);
        res.on('end', () => resolve({ status: res.statusCode ?? 0, body: Buffer.concat(chunks).toString('utf8') }));
      });
      req.on('error', reject);
      req.end();
    });
}
