import {
  ExtensionVersionFooter,
  type ExtensionVersionFooterProps,
} from '../components/version-about';

export function PopupVersionFooterMount(props: ExtensionVersionFooterProps) {
  return <ExtensionVersionFooter {...props} />;
}
