import { Injectable, Pipe, PipeTransform } from '@angular/core';
import { EN } from './en';

@Injectable({ providedIn: 'root' })
export class TranslationService {
  private readonly dict: Record<string, string> = EN;

  /** Look up a key. Missing keys show the key itself so gaps are visible. */
  translate(key: string): string {
    return this.dict[key] ?? key;
  }
}

@Pipe({ name: 't' })
export class TranslatePipe implements PipeTransform {
  constructor(private readonly svc: TranslationService) {}

  transform(key: string | undefined | null): string {
    return key ? this.svc.translate(key) : '';
  }
}
