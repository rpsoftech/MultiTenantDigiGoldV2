import { Routes } from '@angular/router';
import { platformRoutes } from './platform/platform.routes';
import { invoiceRoutes } from './staff/invoices.routes';
import { customerExtraRoutes } from './customer-extra/customer-extra.routes';
import { counterRoutes } from './staff/counter.routes';
import { integrationRoutes } from './staff/integrations.routes';
import { pageConfigRoutes } from './staff/page-config.routes';
import { staffSupportRoutes } from './staff/support.routes';
import { shopRoutes } from './staff/shop.routes';
import { sourceRoutes } from './tenant/providers';
import { sipOnly } from './tenant/sip-availability';

export const routes: Routes = [
  { path: '', pathMatch: 'full', loadComponent: () => import('./home.component').then((m) => m.HomeComponent) },
  ...sourceRoutes,
  ...platformRoutes,
  { path: 'admin/acting', loadComponent: () => import('./staff/acting-page.component').then((m) => m.ActingPageComponent) },
  { path: 'admin/login', loadComponent: () => import('./staff/staff-login.component').then((m) => m.StaffLoginComponent) },
  { path: 'admin/pricing', loadComponent: () => import('./staff/pricing-settings.component').then((m) => m.PricingSettingsComponent) },
  { path: 'admin/fraud', loadComponent: () => import('./staff/fraud-review.component').then((m) => m.FraudReviewComponent) },
  ...integrationRoutes,
  { path: 'admin/forgot', loadComponent: () => import('./staff/forgot-password.component').then((m) => m.ForgotPasswordComponent) },
  { path: 'admin/reset', loadComponent: () => import('./staff/reset-password.component').then((m) => m.ResetPasswordComponent) },
  ...pageConfigRoutes,
  ...invoiceRoutes,
  { path: 'admin/password', loadComponent: () => import('./staff/change-password.component').then((m) => m.ChangePasswordComponent) },
  ...staffSupportRoutes,
  ...customerExtraRoutes,
  ...shopRoutes,
  ...counterRoutes,
  { path: 'login', loadComponent: () => import('./auth/login.component').then((m) => m.LoginComponent) },
  ...['vault', 'buy', 'sip', 'withdraw'].map((page) => ({
    path: page,
    data: { page },
    canActivate: page === 'sip' ? [sipOnly('/vault')] : [],
    loadComponent: () => import('./sections/customer/customer-page.component').then((m) => m.CustomerPageComponent),
  })),
  { path: '**', redirectTo: '' },
];
