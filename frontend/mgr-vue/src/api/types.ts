export type Result<T = any> = {
  code: number;
  message: string;
  data?: T;
};

export type ResultTable<T = any> = {
  code: number;
  message: string;
  data?: {
    list: Array<T>;
    total?: number;
    pageSize?: number;
    currentPage?: number;
  };
};
