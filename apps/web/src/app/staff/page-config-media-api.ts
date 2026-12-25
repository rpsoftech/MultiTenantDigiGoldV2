import { HttpClient, HttpEventType, HttpHeaders, HttpResponse, HttpXhrBackend } from '@angular/common/http';
import { inject, Injectable, signal } from '@angular/core';
import { lastValueFrom, tap } from 'rxjs';
import { API_BASE_URL, toApiError } from '../api/api-client';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

/** The pictures the owner uploads for the shop's pages. */
@Injectable({ providedIn: 'root' })
export class PageConfigMediaApi {
  private readonly staff = inject(StaffApi);
  private readonly auth = inject(StaffAuthService);
  private readonly base = inject(API_BASE_URL);
  /** By XMLHttpRequest: the fetch backend the rest of the app uses reports no upload progress. */
  private readonly http = new HttpClient(inject(HttpXhrBackend));
  /** False until the server says it has somewhere to keep pictures: no upload is offered before that. */
  readonly enabled = signal(false);
  readonly maxBytes = signal(2 * 1024 * 1024);

  async refresh(): Promise<void> {
    try {
      const r = await this.staff.call<{ enabled: boolean; max_bytes: number }>('GET', '/v1/admin/media');
      this.maxBytes.set(r.max_bytes);
      this.enabled.set(r.enabled);
    } catch {
      // The editor works without it, and links can still be typed.
      this.enabled.set(false);
    }
  }

  /** Sends the file as the whole body and answers with its address on the shop's domain. */
  upload(file: Blob, progress: (part: number) => void): Promise<string> {
    return this.staff.retrying(() => this.send(file, progress));
  }

  private async send(file: Blob, progress: (part: number) => void): Promise<string> {
    const headers = new HttpHeaders({ Authorization: `Bearer ${this.auth.accessToken()}` });
    const events = this.http.request<{ url: string }>('POST', `${this.base}/v1/admin/media`, {
      body: file, headers, observe: 'events', reportUploadProgress: true,
    });
    try {
      const last = await lastValueFrom(
        events.pipe(tap((e) => {
          if (e.type === HttpEventType.UploadProgress && e.total) progress(e.loaded / e.total);
        })),
      );
      return (last as HttpResponse<{ url: string }>).body!.url;
    } catch (e) {
      throw toApiError(e);
    }
  }
}
