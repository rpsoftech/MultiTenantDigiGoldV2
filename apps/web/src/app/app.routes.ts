import { Routes } from '@angular/router';

export const routes: Routes = [
  { path: '', pathMatch: 'full', loadComponent: () => import('./home.component').then((m) => m.HomeComponent) },
  { path: 'admin/preview', loadComponent: () => import('./admin/preview.component').then((m) => m.AdminPreviewComponent) },
  { path: '**', redirectTo: '' },
];
