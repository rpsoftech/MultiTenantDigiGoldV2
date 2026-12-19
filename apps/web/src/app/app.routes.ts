import { Routes } from '@angular/router';

export const routes: Routes = [
  { path: '', pathMatch: 'full', loadComponent: () => import('./home.component').then((m) => m.HomeComponent) },
  { path: 'admin/preview', loadComponent: () => import('./admin/preview.component').then((m) => m.AdminPreviewComponent) },
  { path: 'login', loadComponent: () => import('./auth/login.component').then((m) => m.LoginComponent) },
  ...['vault', 'buy', 'sip', 'withdraw'].map((page) => ({
    path: page,
    data: { page },
    loadComponent: () => import('./sections/customer/customer-page.component').then((m) => m.CustomerPageComponent),
  })),
  { path: '**', redirectTo: '' },
];
