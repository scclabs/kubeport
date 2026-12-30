import type { ComponentProps } from "react";
import {
  Avatar as UiAvatar,
  AvatarFallback as UiAvatarFallback,
  AvatarImage as UiAvatarImage,
} from "@ui-sdk/react/avatar";
import { cn } from "@/lib/utils";

function Avatar({ className, ...props }: ComponentProps<typeof UiAvatar>) {
  return (
    <UiAvatar
      className={cn(
        "relative flex size-7 shrink-0 overflow-hidden rounded-full select-none",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function AvatarImage({ className, ...props }: ComponentProps<typeof UiAvatarImage>) {
  return (
    <UiAvatarImage
      className={cn(
        "aspect-square size-full object-cover",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function AvatarFallback({ className, ...props }: ComponentProps<typeof UiAvatarFallback>) {
  return (
    <UiAvatarFallback
      className={cn(
        "flex size-full items-center justify-center rounded-full bg-primary/10 text-xs font-semibold text-primary",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { Avatar, AvatarFallback, AvatarImage };
