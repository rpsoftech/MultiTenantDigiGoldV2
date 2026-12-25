// Helpers of the owner screen tests: an owner api session and, for what no route can create, psql.
import { signInStaff } from './staff.mjs';
import { compose, SHOP_HOST } from './compose.mjs';

export const ownerToken = async () => (await signInStaff()).access_token;

/** Runs SQL as the database owner and returns the unaligned rows. `:shop` is the test shop's internal id. */
export function sql(statement) {
  const shop = `(SELECT tenant_id FROM tenant_domains WHERE domain = '${SHOP_HOST}')`;
  return compose(['exec', '-T', 'postgres', 'psql', '-v', 'ON_ERROR_STOP=1', '-qtA', '-U', 'digigold', '-d', 'digigold'], {
    input: statement.replaceAll(':shop', shop),
    stdio: ['pipe', 'pipe', 'inherit'],
  }).trim();
}
