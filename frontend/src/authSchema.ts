import { z } from "zod";
export const bytes = (v: string) => new TextEncoder().encode(v).length;
export const authSchema = (signup: boolean) =>
  z
    .object({
      name: z
        .string()
        .trim()
        .regex(
          /^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,63}$/,
          "请用字母或数字开头，可含 _ . @ -，最多 64 位",
        ),
      password: z
        .string()
        .refine(
          (v) => bytes(v) >= 10 && bytes(v) <= 72,
          "密码须为 10–72 字节，一个汉字通常占 3 字节",
        ),
      confirm: z.string().optional(),
    })
    .refine((d) => !signup || d.confirm === d.password, {
      path: ["confirm"],
      message: "两次输入的密码不一致",
    });
export type Credentials = z.infer<ReturnType<typeof authSchema>>;
