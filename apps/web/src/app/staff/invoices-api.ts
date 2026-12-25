import { inject, Injectable } from '@angular/core';
import { API_BASE_URL } from '../api/api-client';
import { DownloadLink, Invoice, InvoicePage, InvoiceSettings, Report } from './invoices-types';
import { StaffApi } from './staff-api';

const query = (params: Record<string, string>) => {
  const q = new URLSearchParams(Object.entries(params).filter(([, v]) => v !== ''));
  return q.size ? `?${q}` : '';
};

/** The shop's invoice details, its invoices and the daily reconciliation reports. The session is that of `StaffApi`. */
@Injectable({ providedIn: 'root' })
export class InvoicesApi {
  private readonly staff = inject(StaffApi);
  private readonly base = inject(API_BASE_URL);

  settings(): Promise<InvoiceSettings> {
    return this.staff.call('GET', '/v1/admin/invoice-settings');
  }

  saveSettings(s: InvoiceSettings): Promise<InvoiceSettings> {
    return this.staff.call('PUT', '/v1/admin/invoice-settings', s);
  }

  invoices(cursor = ''): Promise<InvoicePage> {
    return this.staff.call('GET', `/v1/admin/invoices${query({ cursor })}`);
  }

  invoice(uuid: string): Promise<Invoice> {
    return this.staff.call('GET', `/v1/admin/invoices/${encodeURIComponent(uuid)}`);
  }

  creditNote(uuid: string): Promise<Invoice> {
    return this.staff.call('POST', `/v1/admin/invoices/${encodeURIComponent(uuid)}/credit-note`);
  }

  /** The answer's `url` is made absolute against the API, so it can be used as a link as it is. */
  async downloadLink(uuid: string): Promise<DownloadLink> {
    const l = await this.staff.call<DownloadLink>('POST', `/v1/admin/invoices/${encodeURIComponent(uuid)}/download-link`, {});
    return { ...l, url: this.base + l.url };
  }

  reports(from: string, to: string): Promise<Report[]> {
    return this.staff
      .call<{ items: Report[] }>('GET', `/v1/admin/reconciliation/reports${query({ from, to })}`)
      .then((r) => r.items);
  }

  report(uuid: string): Promise<Report> {
    return this.staff.call('GET', `/v1/admin/reconciliation/reports/${encodeURIComponent(uuid)}`);
  }

  versions(date: string): Promise<Report[]> {
    return this.staff
      .call<{ items: Report[] }>('GET', `/v1/admin/reconciliation/days/${encodeURIComponent(date)}/versions`)
      .then((r) => r.items);
  }
}
