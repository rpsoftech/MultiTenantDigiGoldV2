import { Routes } from '@angular/router';
import { sourceRoutes } from './tenant/providers';

export const routes: Routes = [
  { path: '', pathMatch: 'full', loadComponent: () => import('./home.component').then((m) => m.HomeComponent) },
  ...sourceRoutes,
  { path: 'login', loadComponent: () => import('./auth/login.component').then((m) => m.LoginComponent) },
  ...['vault', 'buy', 'sip', 'withdraw'].map((page) => ({
    path: page,
    data: { page },
    loadComponent: () => import('./sections/customer/customer-page.component').then((m) => m.CustomerPageComponent),
  })),
  { path: '**', redirectTo: '' },
];
