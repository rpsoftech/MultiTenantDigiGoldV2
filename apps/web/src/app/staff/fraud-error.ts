import { ApiError, errorKey } from '../api/api-error';

/** Translation key for an error of the fraud routes. */
export function fraudErrorKey(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === 'already_resolved') return 'fraud.error.alreadyResolved';
    if (e.code === 'not_found') return 'fraud.error.notFound';
    if (e.code === 'bad_request') return 'fraud.error.refused';
  }
  return errorKey(e);
}
